import { ActionError, ErrorCodes } from './protocol';

export interface ConnectorLogEntry {
	timestamp: number;
	type: string;
	message: string;
}

const MAX_DIAG_RING = 200;
const MAX_LINE_LEN = 2000;
const PREFIX = '[easyeda-agent] ';
const diagRing: ConnectorLogEntry[] = [];

export function recordConnectorDiag(type: 'info' | 'warn' | 'error', message: string): void {
	const normalized = message.startsWith(PREFIX) ? message : `${PREFIX}${message}`;
	diagRing.push({
		timestamp: Date.now(),
		type,
		message: normalized.slice(0, MAX_LINE_LEN),
	});
	if (diagRing.length > MAX_DIAG_RING) {
		diagRing.splice(0, diagRing.length - MAX_DIAG_RING);
	}
}

export function resetConnectorDiagForTest(): void {
	diagRing.length = 0;
}

// Read only our transport diagnostics. Never clear/export logs or return
// unrelated project, account or third-party extension messages.
export async function readConnectorLogs(limit: unknown): Promise<ConnectorLogEntry[]> {
	if (!Number.isInteger(limit) || (limit as number) < 1 || (limit as number) > 100)
		throw new ActionError(ErrorCodes.MISSING_PAYLOAD_FIELD, 'includeConnectorLogs must be an integer from 1 to 100.');
	const rows = await eda.sys_Log.sort();
	if (!Array.isArray(rows)) throw new ActionError(ErrorCodes.EDA_CALL_FAILED, 'Connector diagnostics are unavailable.');
	if (rows.some(row => typeof row?.message !== 'string'))
		throw new ActionError(ErrorCodes.EDA_CALL_FAILED, `Native log shape is unsupported (fields: ${[...new Set(rows.flatMap(row => row && typeof row === 'object' ? Object.keys(row) : []))].join(',')}).`);
	const sysEntries: ConnectorLogEntry[] = rows.filter(row => row.message.includes(PREFIX)).map(row => {
		if (!Number.isFinite(row.timestamp) || typeof row.type !== 'string')
			throw new ActionError(ErrorCodes.EDA_CALL_FAILED, 'Connector diagnostic metadata is incomplete.');
		return { timestamp: row.timestamp, type: row.type, message: row.message.slice(row.message.indexOf(PREFIX)).slice(0, MAX_LINE_LEN) };
	});
	const seen = new Set<string>();
	const merged: ConnectorLogEntry[] = [];
	for (const entry of [...sysEntries, ...diagRing]) {
		const key = `${entry.timestamp}\0${entry.type}\0${entry.message}`;
		if (seen.has(key)) continue;
		seen.add(key);
		merged.push({ ...entry });
	}
	merged.sort((a, b) => a.timestamp - b.timestamp);
	return merged.slice(-(limit as number));
}
