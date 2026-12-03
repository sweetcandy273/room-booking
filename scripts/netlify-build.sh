#!/bin/sh
# Netlify build: assemble dist/ from the embedded UI files. No npm, no Go.
# Requires BACKEND_URL (https://..., no trailing path) set in the Netlify site environment.
set -eu

SRC="internal/adapter/web/static"
OUT="dist"

BACKEND_URL="${BACKEND_URL:-}"
if [ -z "$BACKEND_URL" ]; then
  echo "ERROR: BACKEND_URL is empty. Set it in Netlify (Site configuration > Environment variables) to the Render URL, e.g. https://room-booking-api.onrender.com" >&2
  exit 1
fi
case "$BACKEND_URL" in
  https://?*) ;;
  *)
    echo "ERROR: BACKEND_URL must start with https:// (got: $BACKEND_URL)" >&2
    exit 1
    ;;
esac
# Strip trailing slashes so the rule is BACKEND/api/:splat.
while :; do
  case "$BACKEND_URL" in
    */) BACKEND_URL="${BACKEND_URL%/}" ;;
    *) break ;;
  esac
done

for f in index.html app.css app.js; do
  [ -f "$SRC/$f" ] || { echo "ERROR: missing $SRC/$f" >&2; exit 1; }
done

rm -rf "$OUT"
mkdir -p "$OUT/static"
cp "$SRC/index.html" "$OUT/index.html"
cp "$SRC/app.css" "$SRC/app.js" "$OUT/static/"
printf '/api/*  %s/api/:splat  200!\n' "$BACKEND_URL" > "$OUT/_redirects"

echo "dist ready; /api/* proxied to $BACKEND_URL"
