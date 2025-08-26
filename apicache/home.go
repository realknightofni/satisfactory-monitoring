package main

import "strings"

// renderHomePage returns a simple HTML page describing apicache
func renderHomePage(cfg Config, session string) string {
	// Build nested list items so each endpoint is on its own line
	pollListItems := ""
	if len(cfg.PollEndpoints) > 0 {
		pollListItems = "<li><code>" + strings.Join(cfg.PollEndpoints, "</code></li><li><code>") + "</code></li>"
	} else {
		pollListItems = "<li><em>None</em></li>"
	}
	histListItems := ""
	if len(cfg.HistoryEndpoints) > 0 {
		histListItems = "<li><code>" + strings.Join(cfg.HistoryEndpoints, "</code></li><li><code>") + "</code></li>"
	} else {
		histListItems = "<li><em>None</em></li>"
	}
	return "<!DOCTYPE html>" +
		"<html lang=\"en\">" +
		"<head>" +
		"<meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">" +
		"<title>apicache</title>" +
		"<style>body{font-family:system-ui,-apple-system,Segoe UI,Roboto,Ubuntu,\"Helvetica Neue\",Arial,sans-serif;line-height:1.5;margin:2rem;max-width:860px} code{background:#f3f3f3;padding:.2em .4em;border-radius:4px} .muted{color:#666} a{color:#0b66d6;text-decoration:none} a:hover{text-decoration:underline} h1{margin-top:0}.status{display:inline-flex;align-items:center;gap:.5rem}.dot{width:10px;height:10px;border-radius:50%;display:inline-block;vertical-align:middle;background:#bbb}.dot.green{background:#2e7d32}.dot.yellow{background:#f9a825}.dot.red{background:#c62828}.mono{font-family:ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, \"Liberation Mono\", \"Courier New\", monospace}</style>" +
		"</head>" +
		"<body>" +
		"<h1>apicache</h1>" +
		"<p class=\"muted\">A lightweight GET-only reverse proxy and cache for Ficsit Remote Monitoring (FRM).</p>" +
		"<p><code>apicache</code> transparently proxies FRM endpoints and records snapshots in Postgres</p>" +
		"<ul>" +
		"<li><strong>Upstream FRM: </strong><code>" + cfg.UpstreamBase + "</code></li>" +
		"<li><strong>Current session: </strong><code>" + session + "</code></li>" +
		"<li><strong>Postgres tables:</strong>" +
		"<ul>" +
		"<li><code>cache_snapshot</code> — list-like JSON is split so each element is its own row</li>" +
		"<li><code>cache_history</code> — history kept for <code>" + cfg.HistoryRetention.String() + "</code></li>" +
		"</ul>" +
		"</li>" +
		"<li><strong>Polled endpoints</strong>: The following endpoints are queried every <code>" + cfg.PollInterval.String() + "</code> and cached." +
		"<ul>" + pollListItems + "</ul>" +
		"</li>" +
		"<li><strong>Endpoints with history</strong> — <code>apicache</code> saves historical data in Postgres (<code>cache_history</code>) for the past <code>" + cfg.HistoryRetention.String() + "</code>:" +
		"<ul>" + histListItems + "</ul>" +
		"</li>" +
		"</ul>" +
		"<h2>FRM Heartbeat</h2>" +
		"<p class=\"status\"><span id=\"status-dot\" class=\"dot\"></span><span>Last successful heartbeat (getSessionInfo): <span id=\"last-ok\" class=\"mono\">-</span> (<span id=\"ago\">-</span> ago)</span></p>" +
		"<script>" +
		`
function refreshStatus(){
    fetch('/status/session', {cache: 'no-store'}).then(r => {
        if(!r.ok) throw new Error('bad status');
        return r.json();
    }).then(d => {
        const now = Date.now()/1000;
        const dot = document.getElementById('status-dot');
        const lastEl = document.getElementById('last-ok');
        const agoEl = document.getElementById('ago');
        if(d.last_ok_unix && d.last_ok_unix > 0){
            const lastMs = d.last_ok_unix * 1000;
            const delta = now - d.last_ok_unix;
            lastEl.textContent = new Date(lastMs).toLocaleString();
            agoEl.textContent = fmtAgo(delta);
            dot.className = 'dot ' + cls(delta);
        } else {
            lastEl.textContent = 'never';
            agoEl.textContent = 'n/a';
            dot.className = 'dot red';
        }
    }).catch(() => {
        const dot = document.getElementById('status-dot');
        dot.className = 'dot red';
    });
}
function cls(delta){ if(delta <= 30) return 'green'; if(delta <= 120) return 'yellow'; return 'red'; }
function fmtAgo(s){ const m = Math.floor(s/60); const sec = Math.floor(s%60); if(m>0) return m+'m '+sec+'s'; return sec+'s'; }
refreshStatus();
setInterval(refreshStatus, 5000);
                ` +
		"</script>" +
		"<h2>Ports</h2>" +
		"<ul>" +
		"<li><code>" + cfg.ListenAddr + "</code> — routes to the upstream FRM host (records snapshots, exports metrics)</li>" +
		"<li><code>" + cfg.CacheListenAddr + "</code> — cached in-memory GETs (TTL <code>" + cfg.MemTTL.String() + "</code>), falls back to upstream on miss</li>" +
		"</ul>" +
		"<h2>Endpoints</h2>" +
		"<ul>" +
		"<li><code>/*</code> &ndash; proxied to FRM upstream. A list of endpoints can be found in the <a href=\"https://docs.ficsit.app/ficsitremotemonitoring/latest/json/Read/Read.html\" target=\"_blank\" rel=\"noopener noreferrer\"> Ficsit Remote Monitoring (FRM) docs</a></li>" +
		"<li><a href=\"/metrics\">/metrics</a> &ndash; Reverse Proxy Prometheus metrics</li>" +
		"</ul>" +
		"</body>" +
		"</html>"
}
