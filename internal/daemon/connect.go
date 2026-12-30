package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/zhoushoujianwork/easyeda-agent/internal/protocol"
)

// defaultPingTimeout is how long a connector WebSocket may go without a ping
// frame before logging a single timeout diagnostic. The connector sends ping
// every 3s and reconnects after 3 missed pongs (~9s), so 15s allows webview
// jitter without affecting connection liveness or connectorTTL (90s).
const defaultPingTimeout = 15 * time.Second

func (s *Server) pingTimeout() time.Duration {
	if s.opts.PingTimeout < 0 {
		return 0
	}
	if s.opts.PingTimeout > 0 {
		return s.opts.PingTimeout
	}
	return defaultPingTimeout
}

func connectorLogTarget(remote string, c *conn) string {
	if id := c.id(); id != "" {
		return fmt.Sprintf("connector %s (windowId=%s)", remote, id)
	}
	return fmt.Sprintf("connector %s", remote)
}

// pingWatcher emits a single timeout log when no ping frame arrives within
// timeout, and a recovery log if a ping arrives later. It is log-only and never
// closes the socket or mutates hub state.
type pingWatcher struct {
	timeout time.Duration
	onPing  chan struct{}
	stop    chan struct{}
	done    chan struct{}
}

func (s *Server) startPingWatcher(remote string, c *conn) *pingWatcher {
	timeout := s.pingTimeout()
	if timeout <= 0 {
		return nil
	}
	w := &pingWatcher{
		timeout: timeout,
		onPing:  make(chan struct{}, 1),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go w.run(s, remote, c)
	return w
}

func (w *pingWatcher) markPing() {
	if w == nil {
		return
	}
	select {
	case w.onPing <- struct{}{}:
	default:
	}
}

func (w *pingWatcher) close() {
	if w == nil {
		return
	}
	close(w.stop)
	<-w.done
}

func (w *pingWatcher) run(s *Server, remote string, c *conn) {
	defer close(w.done)
	timer := time.NewTimer(w.timeout)
	defer timer.Stop()

	lastPing := time.Now()
	timedOut := false

	for {
		if timedOut {
			select {
			case <-w.stop:
				return
			case <-w.onPing:
				select {
				case <-w.stop:
					return
				default:
				}
				elapsed := time.Since(lastPing).Round(time.Millisecond)
				lastPing = time.Now()
				timedOut = false
				s.logf("%s ping recovered after %s", connectorLogTarget(remote, c), elapsed)
				timer.Reset(w.timeout)
			}
			continue
		}

		select {
		case <-w.stop:
			return
		case <-w.onPing:
			lastPing = time.Now()
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(w.timeout)
		case <-timer.C:
			select {
			case <-w.stop:
				return
			case <-w.onPing:
				lastPing = time.Now()
				timer.Reset(w.timeout)
				continue
			default:
			}
			timedOut = true
			s.logf("%s ping timeout (no ping for %s)", connectorLogTarget(remote, c), w.timeout)
		}
	}
}

// handleConnect accepts the connector WebSocket and runs the read loop until the
// connection drops or the daemon shuts down.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// The daemon is localhost-only, but browsers do not apply the
		// same-origin policy to WebSocket handshakes: without this allowlist any
		// page open in the user's browser could register a fake connector window
		// and spoof responses (CWE-346, easyeda-agent#510). Requests without an
		// Origin header (non-browser local processes) are still accepted.
		OriginPatterns: connectorOriginPatterns(),
		// EasyEDA's WebSocket client does not interoperate with permessage-deflate
		// as negotiated by this library; disable compression for compatibility.
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if origin := r.Header.Get("Origin"); origin != "" {
			s.rejectedOrigins.record(origin, time.Now())
		}
		s.logf("connector accept failed from %s (origin=%q): %v; extra origins can be allowed with %s", r.RemoteAddr, r.Header.Get("Origin"), err, connectorOriginsEnv)
		return
	}
	// Snapshots and netlist/BOM artifacts are inlined as base64 in response
	// frames and routinely exceed coder/websocket's 32 KiB default read limit.
	// 32 MiB comfortably covers schematic PNGs and large BOM/netlist files.
	ws.SetReadLimit(32 << 20)
	s.logf("connector connected from %s", r.RemoteAddr)

	// Reads use the daemon's connection context so shutdown unblocks the loop.
	ctx := s.connContext(r)
	c := newConn(ws, time.Now().UTC())
	remote := r.RemoteAddr
	origin := r.Header.Get("Origin")
	ua := r.Header.Get("User-Agent")
	s.logf("connector %s upgraded (origin=%q ua=%q)", remote, origin, ua)
	defer func() {
		c.disconnect()
		s.hub.remove(c.id())
		// A reconnected window starts with clean rolling write health (same
		// lifetime rule as the stale-read guard: a reload IS the recovery).
		s.writeHealth.forget(c.id())
		ws.Close(websocket.StatusNormalClosure, "closing")
		s.logf("connector %s closed", remote)
	}()

	// Identify ourselves first so the connector can verify it reached an
	// easyeda-agent daemon before it registers.
	if err := c.write(ctx, protocol.Handshake{
		Type:    protocol.TypeHandshake,
		Service: Service,
		Version: s.opts.Version,
	}); err != nil {
		s.logf("handshake write failed to %s: %v", r.RemoteAddr, err)
		return
	}
	s.logf("handshake sent to %s", r.RemoteAddr)

	watcher := s.startPingWatcher(remote, c)
	defer watcher.close()

	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			s.logf("connector %s read error: %v", remote, err)
			return
		}
		var typed protocol.Typed
		_ = json.Unmarshal(data, &typed)
		if typed.Type == protocol.TypePing {
			watcher.markPing()
		} else if typed.Type == protocol.TypeResponse {
			s.logResponseFrameSummary(remote, data)
		} else {
			preview := string(data)
			if len(preview) > 80 {
				preview = preview[:80] + "..."
			}
			s.logf("connector %s frame (%d bytes): %s", remote, len(data), preview)
		}
		s.handleFrame(ctx, c, data)
	}
}

// logResponseFrameSummary logs a structured summary for connector response
// frames so error codes and truncated messages stay legible in daemon.log
// without dumping raw oversized JSON payloads.
func (s *Server) logResponseFrameSummary(remote string, data []byte) {
	var summary struct {
		ID    string `json:"id"`
		OK    bool   `json:"ok"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &summary); err != nil {
		s.logf("connector %s resp (%d bytes): <unparseable>", remote, len(data))
		return
	}
	if summary.OK {
		s.logf("connector %s resp id=%s ok=true bytes=%d", remote, summary.ID, len(data))
		return
	}
	code := "UNKNOWN"
	msg := ""
	if summary.Error != nil {
		if summary.Error.Code != "" {
			code = summary.Error.Code
		}
		msg = summary.Error.Message
		if r := []rune(msg); len(r) > 240 {
			msg = string(r[:240]) + "…"
		}
	}
	s.logf("connector %s resp id=%s ok=false bytes=%d code=%s msg=%s", remote, summary.ID, len(data), code, msg)
}

// handleFrame decodes one connector frame by its "type" discriminator and acts
// on it. Malformed or unknown frames are ignored rather than dropping the
// connection.
func (s *Server) handleFrame(ctx context.Context, c *conn, data []byte) {
	now := time.Now().UTC()

	var typed protocol.Typed
	if err := json.Unmarshal(data, &typed); err != nil {
		return
	}

	switch typed.Type {
	case protocol.TypeRegister:
		var msg protocol.Register
		if err := json.Unmarshal(data, &msg); err != nil || msg.WindowID == "" {
			return
		}
		c.applyRegister(msg, now)
		s.hub.add(c)
		s.logf("connector registered windowId=%s version=%s", msg.WindowID, msg.ConnectorVersion)
		if note := staleConnectorNotice(msg.ConnectorVersion, s.opts.Version); note != "" {
			s.logf("%s", note)
		}

	case protocol.TypeContext:
		var msg protocol.ContextMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			return
		}
		if !c.applyContext(msg, now) {
			s.logf("connector ignored context windowId=%q registeredWindowId=%q", msg.WindowID, c.id())
			return
		}
		s.autosave.rearmIfReturned(msg.WindowID, msg.Context())
		// Context identifies the document, not a duplicate transport. Distinct
		// live registrations must remain available for explicit window routing.

	case protocol.TypePing:
		c.touch(now)
		var ping protocol.Ping
		if err := json.Unmarshal(data, &ping); err != nil {
			return
		}
		_ = c.write(ctx, protocol.Pong{Type: protocol.TypePong, ID: ping.ID})

	case protocol.TypeResponse:
		var resp protocol.Response
		if err := json.Unmarshal(data, &resp); err != nil {
			return
		}
		c.touch(now)
		if resp.Context != nil {
			c.applyResponseContext(*resp.Context, now)
		}
		c.deliver(&resp)

	case protocol.TypeLog:
		// Diagnostic line emitted by the connector; surface it in the daemon log
		// so connector-internal events (heartbeat/reconnect) are visible here.
		var msg struct {
			Msg string `json:"msg"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return
		}
		c.touch(now)
		s.logf("connector LOG: %s", msg.Msg)
	}
}

// connContext returns the context used for connector reads: the daemon's
// shutdown context, or the request context when no daemon context is set (e.g.
// in tests that exercise the handler directly).
func (s *Server) connContext(r *http.Request) context.Context {
	if s.connCtx != nil {
		return s.connCtx
	}
	return r.Context()
}

// connectorOriginsEnv lists extra allowed connector origins (comma-separated
// host patterns such as "eda.example.com" or "*.example.com", or
// "scheme://host" patterns), for hosts not in defaultConnectorOrigins.
const connectorOriginsEnv = "EASYEDA_CONNECTOR_ORIGINS"

// defaultConnectorOrigins are the EasyEDA Pro hosts the connector runs in.
// Field logs (DEV, release and CLI daemons) show https://pro.lceda.cn for the
// web editor; the international and other lceda/easyeda subdomains are included
// so the same editor on another official host keeps working.
//
// "https://client" is the EasyEDA Pro desktop client (Electron, seen on Windows
// 4.1.128, easyeda-agent#520). It is matched with its scheme so only exactly
// https://client passes — not http://client or any other host. A browser page
// can only carry that origin from a TLS site named "client", which no public CA
// issues certificates for.
var defaultConnectorOrigins = []string{"lceda.cn", "*.lceda.cn", "easyeda.com", "*.easyeda.com", "https://client"}

func connectorOriginPatterns() []string {
	patterns := append([]string(nil), defaultConnectorOrigins...)
	for _, p := range strings.Split(os.Getenv(connectorOriginsEnv), ",") {
		if p = strings.TrimSpace(p); p != "" {
			patterns = append(patterns, p)
		}
	}
	return patterns
}
