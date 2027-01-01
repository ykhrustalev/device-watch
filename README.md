# device-watch

Lightweight Go + SQLite LAN & Tailscale device presence monitor with an embedded web dashboard.

## Features

- **Layer-2 ARP probing (Linux `AF_PACKET`)**: Watches devices by **MAC address** and/or **IPv4 address** on the local network — works even when OS firewalls drop ICMP ping or Tailscale is turned off, and automatically follows DHCP IP changes via periodic subnet sweeps.
- **Optional Tailscale presence**: Also checks local `tailscale status --json` so laptops remain visible when away from home.
- **Anti-flap debounce**: Transitions online immediately on a hit and offline after `offline_threshold` consecutive misses (default 2 polls).
- **Persistent SQLite history** (pure Go, `modernc.org/sqlite`, WAL mode): Stores every online/offline transition permanently and renders 24-hour timelines, today's total, 7-day / 30-day daily totals, and full activity history.
- **Embedded dark web UI + JSON API**: Auto-refreshes every 30 seconds with zero external frontend dependencies.

## Configuration

```json
{
  "listen": "127.0.0.1:8076",
  "db_path": "/var/lib/device-watch/device-watch.db",
  "interface": "enp2s0",
  "poll_interval_sec": 30,
  "sweep_interval_sec": 120,
  "offline_threshold": 2,
  "timezone": "America/New_York",
  "tailscale_bin": "/run/current-system/sw/bin/tailscale",
  "devices": [
    {
      "id": "aleksandr",
      "name": "Aleksandr",
      "device": "DESKTOP-G2P96FO",
      "mac": "d8:b3:2f:71:37:c5",
      "ip": "10.129.64.10",
      "tailscale_ip": "100.64.0.13"
    }
  ]
}
```

## Running

```bash
go build ./cmd/device-watch
./device-watch -config /etc/device-watch/config.json
```

On Linux, grant `CAP_NET_RAW` (e.g. `AmbientCapabilities=CAP_NET_RAW` in systemd) so it can send and receive ARP frames without running as root.

## HTTP API

- `GET /` — Web dashboard
- `GET /api/status` — Current status, 24h timeline, 7-day daily totals, recent events
- `GET /api/history?device=<id>&days=30` — Extended daily totals and transition history
- `GET /healthz` — Health check
