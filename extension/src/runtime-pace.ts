// 运行时节拍让出、浏览器宿主识别与 CommandGroup 事务辅助。
// 思路参考开源项目 eext-rubberband-autorouter（Apache-2.0），独立实现以适配本连接器。

export const BROWSER_WRITE_CONCURRENCY = 4;

/**
 * 探测当前是否运行在浏览器版 EDA（非桌面客户端）。
 * 缺失 API 或异常时按桌面端（false）处理；不跨调用缓存以便测试与多宿主切换安全。
 */
export function isBrowserRuntime(): boolean {
	try {
		const env = (globalThis as { eda?: { sys_Environment?: { isClient?: () => boolean } } }).eda?.sys_Environment;
		if (env && typeof env.isClient === 'function')
			return env.isClient() === false;
	}
	catch { /* ignore */ }
	return false;
}

/**
 * 让出主线程宏任务。优先使用 globalThis.MessageChannel（绕过浏览器后台标签页
 * setTimeout/rAF 节流及部分 Electron 中假让出的 scheduler.yield）；不可用或构造失败时
 * 回退到 setTimeout(0)。
 */
export function breathe(): Promise<void> {
	const MC = (globalThis as { MessageChannel?: new () => MessageChannel }).MessageChannel;
	if (typeof MC === 'function') {
		return new Promise<void>((resolve) => {
			try {
				const ch = new MC();
				ch.port1.onmessage = () => {
					try { ch.port1.close(); ch.port2.close(); }
					catch { /* ignore */ }
					resolve();
				};
				ch.port2.postMessage(0);
				return;
			}
			catch { /* fallback to setTimeout */ }
			setTimeout(resolve, 0);
		});
	}
	return new Promise<void>(resolve => setTimeout(resolve, 0));
}

/** 仅在浏览器宿主下让出一次宏任务，给异步画布管线应用上一批 delete/create 的机会。 */
export async function paceCanvas(): Promise<void> {
	if (isBrowserRuntime())
		await breathe();
}

export interface CommandGroupOutcome<T> {
	value: T;
	usedCommandGroup: boolean;
	committed: boolean | null;
	warning?: string;
}

interface CommandGroupDocApi {
	beginCommandGroup?: (label: string) => Promise<string | { groupId?: string } | null | undefined>;
	commitCommandGroup?: (groupId: string) => Promise<boolean | undefined>;
	rollbackCommandGroup?: (groupId: string) => Promise<unknown>;
}

/**
 * 当宿主同时暴露 beginCommandGroup / commitCommandGroup / rollbackCommandGroup 时，
 * 将一组画布修改包进单个命令组；组内抛错自动回滚并原样重抛。
 * commitCommandGroup 返回 false 或抛错时显式标记 committed: false 与 warning（绝不假报成功）。
 * 旧宿主缺少任一接口或 beginCommandGroup 失败时无感退化为直接执行。
 */
export async function withCommandGroup<T>(label: string, fn: () => Promise<T>): Promise<CommandGroupOutcome<T>> {
	const docApi = (globalThis as { eda?: { pcb_Document?: CommandGroupDocApi } }).eda?.pcb_Document;
	const hasApi = Boolean(
		docApi
		&& typeof docApi.beginCommandGroup === 'function'
		&& typeof docApi.commitCommandGroup === 'function'
		&& typeof docApi.rollbackCommandGroup === 'function',
	);
	let gid: string | null = null;
	if (hasApi && docApi?.beginCommandGroup) {
		try {
			const gr = await docApi.beginCommandGroup(label);
			const candidate = gr && typeof gr === 'object' ? gr.groupId : gr;
			if (typeof candidate === 'string' && candidate.length > 0)
				gid = candidate;
		}
		catch {
			gid = null;
		}
	}

	if (!gid || !docApi) {
		const value = await fn();
		return { value, usedCommandGroup: false, committed: null };
	}

	let ok = false;
	let value!: T;
	try {
		value = await fn();
		ok = true;
	}
	finally {
		if (!ok) {
			try { await docApi.rollbackCommandGroup?.(gid); }
			catch { /* preserve original error */ }
		}
	}

	try {
		const committed = await docApi.commitCommandGroup?.(gid);
		if (committed === false) {
			return {
				value,
				usedCommandGroup: true,
				committed: false,
				warning: 'commitCommandGroup returned false — canvas state unverified, fresh readback required',
			};
		}
		return { value, usedCommandGroup: true, committed: true };
	}
	catch (err) {
		const detail = err instanceof Error ? err.message : String(err);
		return {
			value,
			usedCommandGroup: true,
			committed: false,
			warning: `commitCommandGroup threw (${detail}) — canvas state unverified, fresh readback required`,
		};
	}
}
