# MusicTwin 🎵

A self-hosted music taste matchmaker. Connect your Last.fm, ListenBrainz,
Jellyfin, or Navidrome accounts and find other people on the same instance
who share your taste in artists.

No third-party dependencies. No analytics. No CDN. Single binary. Plain HTTP — TLS is left to your reverse proxy.

---

## Features

- **Four sources**: Last.fm · ListenBrainz · Jellyfin · Navidrome/OpenSubsonic
- **Jaccard matching**: computes pairwise artist overlap across all profiles
- **MusicBrainz IDs**: used as canonical keys so the same artist from different
  sources merges correctly, even if the name is spelled differently
- **Full transparency**: every outbound HTTP call is logged per-profile — you
  can see the exact URL (passwords replaced with `***`, API keys sent in
  headers and never logged)
- **Privacy controls**: three levels per field (`public` / `matches-only` / `private`)
  — data is always used for matching but you control what others can see
- **Personal info**: display name, bio, location, avatar color — all individually
  gated by the privacy controls
- **Single binary**: Go backend + vanilla JS frontend, embedded, no Node, no bundler

---

## Sources — what gets sent where

| Source | Endpoint called | Auth | What's logged |
|---|---|---|---|
| **Last.fm** | `ws.audioscrobbler.com/2.0/?method=user.gettopartists` | None (public) | Full URL |
| **ListenBrainz** | `api.listenbrainz.org/1/stats/user/:username/artists` | None (public) | Full URL |
| **Jellyfin** | `YOUR_SERVER/Artists?sortBy=PlayCount&userId=…` | API key in header | URL only — key never in log |
| **Navidrome** | `YOUR_SERVER/rest/getAlbumList2` + `getArtistInfo2` | MD5+salt hash per request | URL with password replaced by `***` |

The Fetch log in each profile shows every request ever made for that profile.

### Jellyfin — no plugin required

Uses the native `GET /Artists` endpoint sorted by play count. The API key is
sent in the `X-Emby-Authorization` HTTP header and **never appears in the
fetch log or any URL**.

To get your Jellyfin user ID: Admin → Users → click your user → the UUID is
in the browser URL bar.

### Navidrome — OpenSubsonic compatible

Uses `getAlbumList2?type=frequent` (most-played albums) aggregated per artist,
plus `getArtistInfo2` to resolve MusicBrainz IDs. The Subsonic spec requires
credentials to be sent as `MD5(password + salt)` — plaintext passwords are
never transmitted or stored in logs.

---

## Deployment

musictwin serves plain HTTP on `:7331`. **TLS is intentionally not handled
by the binary** — terminate it at your reverse proxy (Caddy, Nginx, Traefik,
etc.) and proxy to `http://musictwin:7331`. This is standard practice for
containerised self-hosted apps and keeps the binary simple and auditable.

Example Caddy snippet:

```
musictwin.example.com {
    reverse_proxy musictwin:7331
}
```

Do not expose port 7331 directly to the internet without TLS in front of it.

---

## Running

### Docker (recommended)

```yaml
# docker-compose.yml
services:
  musictwin:
    image: ghcr.io/vincent/musictwin:latest
    ports:
      - "7331:7331"
    volumes:
      - ./data:/data
    restart: unless-stopped
```

```sh
docker compose up -d
# open http://localhost:7331
```

### From source

```sh
git clone https://github.com/vincent/musictwin
cd musictwin
go build -o musictwin .
./musictwin -database ./musictwin.sqlite -addr :7331
```

---

## Privacy model

Each field on a profile has one of three visibility levels:

| Level | Meaning |
|---|---|
| `public` | Anyone on this instance can see it |
| `matches-only` | Only confirmed matches (score > 0) can see it |
| `private` | Never shown to others — still used for matching |

The source label (e.g. "shared via Jellyfin") is controlled separately from
the artist name itself. You can keep the source private while still matching
on that data.

Play counts are `matches-only` by default.

---

## Flags

| Flag | Default | Description |
|---|---|---|
| `-database` | `/data/musictwin.sqlite` | SQLite database path |
| `-addr` | `:7331` | HTTP listen address |

---

## License

AGPL-2.0
