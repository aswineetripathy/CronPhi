#!/usr/bin/env bash
# Builds the Godot game client for the web (Play Game PRD section 5) into web/public/games/:
#
#   GODOT=/path/to/Godot_v4.x scripts/build-games.sh
#
# - exports games/godot with the single-threaded Web preset (export templates must be installed);
# - replaces Godot's page with our own (no inline script, so the game page's strict CSP holds) and
#   keeps Godot's engine config as config.json for loader.js;
# - puts everything in a directory named by a hash of its contents (so browsers and the service
#   worker cache it forever, and an update downloads once);
# - writes Brotli copies (*.br) next to every file, which the server sends when the browser takes Brotli;
# - writes games/current.json, which the guest app reads to find the current build.
# Older builds are removed. The output is build output: it is not committed.
set -euo pipefail
cd "$(dirname "$0")/.."

GODOT=${GODOT:-$(command -v godot || true)}
[[ -x "$GODOT" ]] || { echo "Set GODOT to the Godot 4.7 editor binary" >&2; exit 1; }
PROJECT=games/godot
OUT=web/public/games
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

"$GODOT" --headless --path "$PROJECT" --import >/dev/null 2>&1 || true
"$GODOT" --headless --path "$PROJECT" --export-release "Web" "$TMP/index.html" 2>&1 | grep -E "ERROR|error" && { echo "export failed" >&2; exit 1; } || true
for f in index.js index.wasm index.pck index.audio.worklet.js index.audio.position.worklet.js; do
  [[ -s "$TMP/$f" ]] || { echo "export is missing $f" >&2; exit 1; }
done

node - "$TMP" "$PROJECT/web" "$OUT" <<'JS'
const fs = require("fs"), path = require("path"), crypto = require("crypto"), zlib = require("zlib");
const [tmp, shell, out] = process.argv.slice(2);
// Godot's own page carries the engine config inline; keep it as JSON for loader.js.
const html = fs.readFileSync(path.join(tmp, "index.html"), "utf8");
const m = html.match(/const GODOT_CONFIG = (\{.*?\});/s);
if (!m) throw new Error("GODOT_CONFIG not found in the exported page");
const config = JSON.parse(m[1]);
if (config.serviceWorker) throw new Error("turn off the Godot PWA/service worker option");
fs.writeFileSync(path.join(tmp, "config.json"), JSON.stringify(config));
for (const f of ["index.html", "loader.js", "shell.css"]) fs.copyFileSync(path.join(shell, f), path.join(tmp, f));
const files = ["index.html", "loader.js", "shell.css", "config.json", "index.js", "index.wasm", "index.pck",
  "index.audio.worklet.js", "index.audio.position.worklet.js"];
const hash = crypto.createHash("sha256");
for (const f of files) hash.update(f).update(fs.readFileSync(path.join(tmp, f)));
const version = hash.digest("hex").slice(0, 12);
fs.mkdirSync(out, { recursive: true });
for (const d of fs.readdirSync(out)) if (d !== version) fs.rmSync(path.join(out, d), { recursive: true, force: true });
const dir = path.join(out, version);
fs.mkdirSync(dir, { recursive: true });
let raw = 0, br = 0;
for (const f of files) {
  const data = fs.readFileSync(path.join(tmp, f));
  fs.writeFileSync(path.join(dir, f), data);
  raw += data.length;
  if (data.length > 1024) {
    const c = zlib.brotliCompressSync(data, { params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 11,
      [zlib.constants.BROTLI_PARAM_LGWIN]: 24, [zlib.constants.BROTLI_PARAM_SIZE_HINT]: data.length } });
    fs.writeFileSync(path.join(dir, f + ".br"), c);
    br += c.length;
  } else {
    br += data.length;
  }
}
fs.writeFileSync(path.join(out, "current.json"), JSON.stringify({ version, entry: `/games/${version}/index.html`, bytes: raw, brotli_bytes: br }) + "\n");
console.log(`games ${version}: ${(raw / 1e6).toFixed(1)} MB, ${(br / 1e6).toFixed(2)} MB with Brotli -> ${dir}`);
// Play Game PRD 5.3: the whole download stays under 10 MB on the wire.
if (br > 10e6) { console.error(`the game build is ${(br / 1e6).toFixed(2)} MB with Brotli; the budget is 10 MB`); process.exit(1); }
JS
