# Simitify server

Install Go 1.25 or newer, [yt-dlp](https://github.com/yt-dlp/yt-dlp#installation), and FFmpeg with ffprobe. All three executables must be available on PATH. yt-dlp downloads supported links, merges or converts media to MP4 or M4A, and embeds metadata and artwork when available. Video downloads select a stream at 720p or below.

Run the server from this directory with `go run .`. It listens on port 8080 by default. Set `SIMITIFY_LISTEN` to change the address and `SIMITIFY_DATA_DIR` to change the storage directory. The default is `server/data` when started from this directory.

`POST /api/create` accepts `{"url":"https://example.com/video","kind":"audio"}` and returns HTTP 202 after the job has been saved. Processing continues in the background. The server retries pending jobs on restart. A failed link can be submitted again to retry it. Set `kind` to `audio` for music or `video` for video. Each URL and kind is deduplicated separately. Requests without a kind retain automatic format detection.

`GET /data` shows a browsable tree of files in the server data directory.

`GET /api` returns completed items as `{"items":[...]}`, matching the mobile app. The returned `media` and optional `artwork` URLs serve the files under `/media/`. Failed and pending jobs are recorded in `data/catalog.json` and are omitted from sync until processing succeeds.

Point the mobile app at the deployed HTTPS server using `--dart-define=SIMITIFY_CATALOG_URL=https://your-host/api`. The iOS share extension uses its Xcode `SIMITIFY_CATALOG_URL` build setting. For local Android emulator development, use `http://10.0.2.2:8080/api` with a debug build configured to allow local cleartext traffic. A physical device must be able to reach the server, and production mobile builds require HTTPS.

The server accepts network links and writes downloaded files to its local storage. Run it on a trusted network or put authentication and access controls in front of it before exposing it publicly.

To have the server install its own media tools on startup, run `SIMITIFY_DOWNLOAD_TOOLS=true go run .`. It downloads yt-dlp and a static FFmpeg build into `SIMITIFY_DATA_DIR/bin`, verifies the publishers' checksums, and uses those executables for media processing. This option supports Linux amd64 and arm64 and selects the musl yt-dlp build when a musl loader is present (including on Alpine); FFmpeg archives are extracted using a built-in Go library, with no `xz` executable required. Setup logs are enabled by default and show downloads, periodic download progress, verification, extraction, and tool checks. The server starts listening while the tools are prepared, and media jobs wait until installation succeeds. If installation fails, the error is logged and jobs remain pending until the server is restarted. Existing working copies are reused on later starts. Without the option, the server uses tools on PATH.


To enable remote commands, set a strong `SIMITIFY_COMMAND_PASSWORD` before starting the server. The endpoint is disabled when this variable is empty. Send a `POST /api/command` request with the header `Authorization: Bearer YOUR_PASSWORD` and JSON such as `{"command":"cat /etc/os-release; uname -m"}`. The JSON response contains combined output, the exit code, and whether output was truncated. Commands run through `/bin/sh` as the server user, with a 30-second timeout and a 1 MiB output limit. This is not an SSH connection or interactive terminal. Use HTTPS and restrict access to trusted clients: anyone with the password can run commands with the server's privileges.

To supply authenticated yt-dlp cookies, export them in Netscape cookies.txt format and upload the file with the same password used for the command endpoint:

```sh
curl -X PUT https://YOUR_SERVER/api/cookies \
  -H "Authorization: Bearer YOUR_PASSWORD" \
  -H "Content-Type: text/plain" \
  --data-binary @cookies.txt
```

The endpoint is disabled unless `SIMITIFY_COMMAND_PASSWORD` is set. It replaces `SIMITIFY_DATA_DIR/cookies.txt`, limits uploads to 2 MiB, and creates the file with owner-only permissions. yt-dlp uses the file for metadata and media downloads whenever it exists. Cookies grant access to your accounts; use HTTPS and restrict access to trusted clients. Remove the file from the data directory to stop using cookies.
