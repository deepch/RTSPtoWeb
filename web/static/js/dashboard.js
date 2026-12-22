(async function refresh() {
  const status = document.querySelector('main [role=status]');
  try {
    const response = await fetch('/dashboard', {signal: AbortSignal.timeout(8000)});
    if (!response.ok) {
      status.textContent = 'Dashboard unavailable · HTTP ' + response.status;
      if ([401,403].includes(response.status)) return;
    } else {
      const { payload } = await response.json();
      status.textContent = 'Server uptime ' + payload.uptime_s + ' s · ' + payload.goroutines + ' goroutines · ' + payload.viewers + ' viewers · ' + Math.round(payload.bps/1000) + ' kb/s';
      const rows = payload.channels.sort((a,b) => a.stream.localeCompare(b.stream) || a.channel.localeCompare(b.channel));
      document.querySelector('main tbody').replaceChildren(...rows.map(c => {
        const tr = document.createElement('tr');
        for (const value of [c.name || c.stream, c.channel, c.state, c.fps.toFixed(1), Math.round(c.bps/1000),
          c.codecs?.join(', '), c.viewers, c.uptime_s, c.errors, c.reconnects, c.dial_ms, c.packet_age_ms]) {
          tr.insertCell().textContent = value ?? '—';
        }
        return tr;
      }));
    }
  } catch { status.textContent = 'Dashboard unavailable'; }
  setTimeout(refresh, 3000);
})();
