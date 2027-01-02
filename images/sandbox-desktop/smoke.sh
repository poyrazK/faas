#!/usr/bin/env bash
# Smoke test of the sandbox desktop image (ADR-20261124075005 rollout step 2):
# start the desktop as the session's uid with no network, wait for it, and
# drive it with gregale-desktop: size, a screenshot, pointer, keys, typing,
# an app launch and its window, a session recording (amendment 7), and both
# live view ports with the clipboard and a file drop (amendment 8), and the
# accessibility tree with element actions (amendment 9), and a desktop
# profile saved and loaded back into the running desktop (amendment 10). Then a warm snapshot's
# prewarm (§3b): it must leave nothing running, and a start after it must
# come up as on a fresh boot.
#
#   bash images/sandbox-desktop/smoke.sh IMAGE_REF [PLATFORM]
set -euo pipefail

image_ref=${1:?image reference is required}
platform=${2:-linux/amd64}
name="gregale-desktop-smoke-$$"
warm="${name}-prewarm"
out=$(mktemp -d)
cleanup() {
  docker rm -f "${name}" "${warm}" >/dev/null 2>&1 || true
  rm -rf "${out}"
}
trap cleanup EXIT

# The recording and profile areas are guest-init's in a VM; here they are
# directories of the container's own.
docker run -d --name "${name}" --platform "${platform}" --network none --user 1000:1000 \
  -e HOME=/home/app -e GREGALE_BROWSER_RECORDING_AREA=/tmp/rec -e GREGALE_BROWSER_PROFILE_AREA=/tmp/profile-area --shm-size 256m \
  --entrypoint /usr/local/bin/gregale-desktop "${image_ref}" start --resolution 1280x800 >/dev/null

gd() { docker exec "${name}" /usr/local/bin/gregale-desktop "$@"; }
# vnc_settled waits until no client holds the live view's input VNC port
# (5900, 170C in /proc/net/tcp), then past start's hand-back watch, which
# samples it every second, so a hand-back the client made is already marked.
vnc_settled() {
  local rc
  for _ in $(seq 1 60); do
    rc=0
    docker exec "${name}" sh -c 'cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk '\''$2 ~ /:170C$/ && $4 == "01" {found=1} END {exit found ? 0 : 1}'\''' || rc=$?
    if (( rc == 1 )); then
      sleep 2
      return 0
    fi
    (( rc == 0 )) || { echo "vnc_settled: docker exec failed (exit ${rc})" >&2; exit 1; }
    sleep 0.25
  done
  echo "a VNC client still holds port 5900 after 15 s" >&2
  exit 1
}

started=$(date +%s%N)
gd wait --timeout 45
echo "ready in $(( ($(date +%s%N) - started) / 1000000 )) ms"

size=$(gd size)
[[ "${size}" == 1280x800 ]] || { echo "size = ${size}, want 1280x800" >&2; exit 1; }

gd screenshot >"${out}/screen.png"
head -c 8 "${out}/screen.png" | od -An -tx1 | grep -q '89 50 4e 47' || { echo "screenshot is not a PNG" >&2; exit 1; }
# A bare root window compresses to a few hundred bytes; the panel and icons
# do not.
(( $(wc -c <"${out}/screen.png") > 4096 )) || { echo "the first screenshot after ready is blank" >&2; exit 1; }
gd screenshot --base64 | base64 -d >"${out}/screen-b64.png"
head -c 8 "${out}/screen-b64.png" | od -An -tx1 | grep -q '89 50 4e 47' || { echo "screenshot --base64 is not a PNG" >&2; exit 1; }
gd screenshot --format jpeg --quality 60 >"${out}/screen.jpg"
head -c 3 "${out}/screen.jpg" | od -An -tx1 | grep -q 'ff d8 ff' || { echo "screenshot is not a JPEG" >&2; exit 1; }
echo "screenshot png $(wc -c <"${out}/screen.png") bytes, jpeg $(wc -c <"${out}/screen.jpg") bytes"
# The PNG is read straight from the X server: ImageMagick must decode it to
# the screen's size and nearly the pixels its own import sees (the panel
# clock may tick in between).
dims=$(docker exec -i "${name}" identify -format '%wx%h' png:- <"${out}/screen.png")
[[ "${dims}" == 1280x800 ]] || { echo "screenshot decodes as ${dims}, want 1280x800" >&2; exit 1; }
docker exec -e DISPLAY=:0 "${name}" sh -c 'import -silent -window root /tmp/im.png && gregale-desktop screenshot >/tmp/gd.png'
differ=$(docker exec "${name}" sh -c 'compare -metric AE /tmp/im.png /tmp/gd.png null: 2>&1' | cut -d' ' -f1)
(( ${differ%.*} < 10240 )) || { echo "screenshot differs from ImageMagick's in ${differ} pixels" >&2; exit 1; }

# Moving or clicking where the pointer already is returns (xdotool's
# mousemove --sync never did).
gd move 100 200
timeout 10 docker exec "${name}" gregale-desktop move 100 200 || { echo "a move to the pointer's spot hung" >&2; exit 1; }
timeout 10 docker exec "${name}" gregale-desktop click 100 200 || { echo "a click at the pointer's spot hung" >&2; exit 1; }
cursor=$(gd cursor)
[[ "${cursor}" == "100 200" ]] || { echo "cursor = ${cursor}, want 100 200" >&2; exit 1; }
gd click 640 400
gd click 640 400 --button right
gd key Escape
gd scroll down 3
gd drag 10 10 50 50

# Bad input exits 2 and does nothing.
set +e
gd click 5000 10 2>/dev/null; [[ $? == 2 ]] || { echo "an off-screen click did not exit 2" >&2; exit 1; }
gd key '$(reboot)' 2>/dev/null; [[ $? == 2 ]] || { echo "a bad key did not exit 2" >&2; exit 1; }
set -e

# Session recording: from here the recorder keeps the frames that change,
# the focused window and act's actions.
docker exec "${name}" mkdir -p -m 700 /tmp/rec
gd record-on --max-bytes 104857600 --fps 2 --segment-sec 10
action=0b9f3c2e-1d4a-4c8b-9e2f-123456789abc
gd act --action-id "${action}" -- key Escape

gd launch mousepad
for _ in $(seq 1 40); do
  if gd windows --app mousepad | grep -q .; then break; fi
  sleep 0.25
done
gd windows --app mousepad | grep -q . || { echo "mousepad has no window" >&2; gd windows >&2; exit 1; }
sleep 1
gd type -- 'hello from gregale'
gd key ctrl+a ctrl+c
window=$(gd window)
echo "focused: ${window}"

gd launch chromium -- about:blank
for _ in $(seq 1 60); do
  if gd windows --app chromium | grep -q .; then break; fi
  sleep 0.5
done
gd windows --app chromium | grep -q . || { echo "chromium has no window" >&2; exit 1; }

# open on a URL goes to Chromium (helpers.rc), not to Xfce's "Choose
# Preferred Application" dialog. Nothing listens on port 9, so Chromium's
# error page takes the host as its title.
gd open http://127.0.0.1:9/smoke-open >/dev/null
for _ in $(seq 1 40); do
  if gd windows | grep -qi 'preferred application'; then echo "open asked for a preferred application:" >&2; gd windows >&2; exit 1; fi
  if gd windows --app chromium | grep -q '127\.0\.0\.1'; then break; fi
  sleep 0.25
done
gd windows --app chromium | grep -q '127\.0\.0\.1' || { echo "open did not show the URL in chromium:" >&2; gd windows >&2; exit 1; }

sleep 2
take=$(gd recording-take --final)
segments=$(python3 -c 'import json,sys; t=json.load(sys.stdin); assert t["recording"], t; print(" ".join(str(s["n"]) for s in t["segments"])); print(sum(s["frames"] for s in t["segments"]), file=sys.stderr)' <<<"${take}" 2>"${out}/frames")
frames=$(cat "${out}/frames")
if [[ -z "${segments}" ]] || (( frames < 2 )); then
  echo "recording: segments '${segments}', ${frames} frames: ${take}" >&2
  exit 1
fi
events=$(docker exec "${name}" sh -c 'cat /tmp/rec/segments/*/events.jsonl')
for want in '"type":"started"' '"type":"window"' "\"action_id\":\"${action}\"" '"type":"action_end"'; do
  grep -qF "${want}" <<<"${events}" || { echo "recording timeline lacks ${want}: ${events}" >&2; exit 1; }
done
docker exec "${name}" sh -c 'ls /tmp/rec/segments/*/*.jpg | head -1 | xargs head -c 3' | od -An -tx1 | grep -q 'ff d8 ff' ||
  { echo "recording frames are not JPEGs" >&2; exit 1; }
# shellcheck disable=SC2086 # one argument per segment number
gd recording-ack ${segments}
[[ -z "$(docker exec "${name}" ls /tmp/rec/segments)" ]] || { echo "recording-ack left segments" >&2; exit 1; }
echo "recording: segments ${segments}, ${frames} frames"

# The live view ports (amendment 8): page, VNC bridge, file drop.
docker exec -i "${name}" python3 -I - < "$(dirname "$0")/view_smoke.py"
# The check's own WebSocket held the input VNC port for a moment, which the
# hand-back watch may have seen as a person leaving: clear it, so the
# hand-back checks below start from none.
vnc_settled
gd profile-handback >/dev/null
# Clipboard: what an agent sets is what the desktop's clipboard holds.
gd clipboard set -- "copied by smoke"
clip=$(gd clipboard get)
[[ "${clip}" == "copied by smoke" ]] || { echo "clipboard get = '${clip}'" >&2; exit 1; }

# The accessibility tree (amendment 9): a GTK program's text, then a page's
# field and button in Chromium, set and pressed through accessibility.
gd tree --scope all --app mousepad > "${out}/mousepad-tree"
grep -q 'hello from gregale' "${out}/mousepad-tree" || { echo "mousepad's tree lacks its text:" >&2; cat "${out}/mousepad-tree" >&2; exit 1; }
gd launch chromium -- 'data:text/html,<title>a11y</title><input aria-label="Query"><button onclick="document.title=document.querySelector(`input`).value">Go</button>'
for _ in $(seq 1 40); do
  gd tree --scope all --app chromium > "${out}/page-tree" 2>&1 || true
  if grep -q '"Query"' "${out}/page-tree" && grep -q -E '(push )?button "Go"' "${out}/page-tree"; then break; fi
  sleep 0.5
done
field=$(sed -n -E 's/^ *\[([0-9]+)\] [a-z ]+ "Query".*/\1/p' "${out}/page-tree" | head -1)
go=$(sed -n -E 's/^ *\[([0-9]+)\] (push )?button "Go".*/\1/p' "${out}/page-tree" | head -1)
[[ -n "${field}" && -n "${go}" ]] || { echo "the page's tree lacks its field or button:" >&2; cat "${out}/page-tree" >&2; exit 1; }
gd element "${field}" set_text -- "typed by a11y"
gd element "${go}" click
for _ in $(seq 1 20); do
  if gd windows --app chromium | grep -q 'typed by a11y'; then break; fi
  sleep 0.25
done
gd windows --app chromium | grep -q 'typed by a11y' ||
  { echo "the page's button did not see the text set through accessibility:" >&2; gd windows >&2; exit 1; }
set +e
gd element 9999 click 2>/dev/null; [[ $? == 1 ]] || { echo "an unknown ref did not exit 1" >&2; exit 1; }
set -e
echo "tree: $(head -1 "${out}/page-tree"); field ${field} set, button ${go} pressed"

# LibreOffice (amendment 28): a spreadsheet opens with nothing over it, a cell
# set through the tree and one typed by hand are saved as given with no
# question asked, no lock file stays beside it, and a start after a kill opens
# the file and not the recovery window. PDFs open in Chromium.
docker exec "${name}" sh -c 'mkdir -p /tmp/office && cd /tmp/office && printf "item,qty\nApple,3\nPear,5\n" >orders.csv &&
  soffice --headless --convert-to xlsx orders.csv >/dev/null 2>&1 && soffice --headless --convert-to pdf orders.csv >/dev/null 2>&1 && test -s orders.xlsx && test -s orders.pdf'
# office_opens opens the spreadsheet and waits for its window, which must be
# the only one LibreOffice shows.
office_opens() {
  gd open /tmp/office/orders.xlsx >"${out}/office-open"
  for _ in $(seq 1 60); do
    if gd windows | grep -q 'orders\.xlsx'; then break; fi
    sleep 0.5
  done
  sleep 2
  gd windows >"${out}/office-windows"
  if [[ $(grep -ci 'office' "${out}/office-windows") == 1 ]] && grep -q 'orders\.xlsx' "${out}/office-windows"; then return 0; fi
  echo "opening a spreadsheet showed other windows ($1):" >&2
  cat "${out}/office-open" "${out}/office-windows" >&2
  exit 1
}
office_opens "first start"
gd tree >"${out}/sheet-tree"
for want in 'table cell "A1".*value="item"' 'table cell "B3".*value="5"'; do
  grep -q "${want}" "${out}/sheet-tree" || { echo "the sheet's tree lacks ${want}:" >&2; cat "${out}/sheet-tree" >&2; exit 1; }
done
! grep 'table cell' "${out}/sheet-tree" | grep -q disabled || { echo "the sheet's cells read as disabled" >&2; exit 1; }
cell=$(sed -n -E 's/^ *\[([0-9]+)\] table cell "A3".*/\1/p' "${out}/sheet-tree")
# Without completion and corrections these stay what they are.
gd element "${cell}" set_text -- 'TWo "1/2"'
gd type -- 'App'
gd key Return ctrl+s
sleep 2
gd windows | grep -ci 'office' | grep -qx 1 || { echo "saving asked a question:" >&2; gd windows >&2; exit 1; }
strings=$(docker exec "${name}" python3 -I -c 'import re, zipfile; print(re.findall(r"<t[^>]*>([^<]*)</t>", zipfile.ZipFile("/tmp/office/orders.xlsx").read("xl/sharedStrings.xml").decode()))')
for want in "'TWo \"1/2\"'" "'App'" "'Apple'"; do
  grep -qF "${want}" <<<"${strings//&quot;/\"}" || { echo "the saved sheet lacks ${want}: ${strings}" >&2; exit 1; }
done
[[ -z "$(docker exec "${name}" sh -c 'ls -A /tmp/office | grep lock || true')" ]] || { echo "a lock file is beside the document" >&2; exit 1; }
docker exec "${name}" pkill -9 -f soffice.bin
sleep 1
office_opens "after a kill"
docker exec "${name}" pkill -9 -f soffice.bin
# New slides open without the template chooser over them.
gd launch loimpress >/dev/null
for _ in $(seq 1 60); do
  if gd windows | grep -q 'LibreOffice Impress'; then break; fi
  sleep 0.5
done
sleep 2
gd windows >"${out}/impress-windows"
if [[ $(grep -ci 'office' "${out}/impress-windows") != 1 ]] || ! grep -q 'LibreOffice Impress' "${out}/impress-windows"; then
  echo "new slides showed other windows:" >&2
  cat "${out}/impress-windows" >&2
  exit 1
fi
docker exec "${name}" pkill -9 -f soffice.bin
gd open /tmp/office/orders.pdf >/dev/null
for _ in $(seq 1 40); do
  if gd windows --app chromium | grep -q 'orders\.pdf'; then break; fi
  sleep 0.25
done
gd windows --app chromium | grep -q 'orders\.pdf' || { echo "a PDF did not open in chromium:" >&2; gd windows >&2; exit 1; }
[[ $(docker exec "${name}" fc-match -f '%{family}' ':lang=ja') == *CJK* ]] || { echo "no font for Japanese" >&2; exit 1; }
echo "office: spreadsheet read, edited and saved; $(grep -c 'table cell' "${out}/sheet-tree") cells in its tree"

# Desktop profiles (amendment 10): save home without its caches, change
# home, then load the save into the running desktop, as vmmd does after
# unpacking it: the session's programs stop and Xfce starts again on the
# saved home, while the X server and the live view keep running.
docker exec "${name}" sh -c 'mkdir -p ~/Desktop ~/.cache/x && echo kept >~/Desktop/profile.txt && echo c >~/.cache/x/c'
saved=$(gd profile-save)
docker exec "${name}" sh -c 'test -f /tmp/profile-area/save/Desktop/profile.txt && test ! -e /tmp/profile-area/save/.cache' ||
  { echo "the profile copy is wrong: ${saved}" >&2; exit 1; }
docker exec "${name}" sh -c 'mv /tmp/profile-area/save /tmp/profile-area/load && echo changed >~/Desktop/profile.txt && echo x >~/extra.txt'
gd launch mousepad
for _ in $(seq 1 50); do docker exec "${name}" pgrep -x mousepad >/dev/null && break; sleep 0.2; done
xvfb=$(docker exec "${name}" pgrep -x Xvfb)
started=$(date +%s%N)
gd profile-load >/dev/null
echo "profile load in $(( ($(date +%s%N) - started) / 1000000 )) ms (saved ${saved})"
[[ $(docker exec "${name}" cat /home/app/Desktop/profile.txt) == kept ]] || { echo "home is not the saved profile" >&2; exit 1; }
docker exec "${name}" sh -c 'test ! -e ~/extra.txt && test ! -e /tmp/profile-area/load' ||
  { echo "the load left the old home or its copy" >&2; exit 1; }
! docker exec "${name}" pgrep -x mousepad >/dev/null || { echo "a program outlived the profile load" >&2; exit 1; }
[[ $(docker exec "${name}" pgrep -x Xvfb) == "${xvfb}" ]] || { echo "the X server restarted on a profile load" >&2; exit 1; }
gd wait --timeout 1
[[ $(gd profile-handback) == '{"handback":false}' ]] || { echo "a hand-back with no viewer" >&2; exit 1; }
# A viewer that holds the input port and leaves is a hand-back, reported
# once.
docker exec "${name}" python3 -I -c '
import socket, time
s = socket.create_connection(("127.0.0.1", 6080), timeout=10)
s.sendall(b"GET /websockify HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
          b"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: binary\r\n\r\n")
data = b""
while b"RFB 003." not in data:
    chunk = s.recv(4096)
    if not chunk:
        raise SystemExit("the live view closed before the VNC banner")
    data += chunk
time.sleep(2.5)
s.close()
'
vnc_settled
[[ $(gd profile-handback) == '{"handback":true}' ]] || { echo "a viewer left without a hand-back" >&2; exit 1; }
[[ $(gd profile-handback) == '{"handback":false}' ]] || { echo "a hand-back was reported twice" >&2; exit 1; }

echo "processes (RSS MB):"
docker exec "${name}" ps -eo rss=,comm= | awk '{t+=$1; printf "  %6.1f %s\n", $1/1024, $2} END {printf "  %6.1f total\n", t/1024}' | sort -n | tail -12

# Prewarm, then start again in the same container, as a restored warm
# snapshot does. PID 1 is the container's sleep, which reaps nothing, so the
# zombies it is left do not count; guest-init reaps them in a VM.
docker run -d --name "${warm}" --platform "${platform}" --network none --user 1000:1000 \
  -e HOME=/home/app --shm-size 256m --entrypoint sleep "${image_ref}" infinity >/dev/null
started=$(date +%s%N)
docker exec "${warm}" /usr/local/bin/gregale-desktop prewarm
echo "prewarm in $(( ($(date +%s%N) - started) / 1000000 )) ms"
left=$(docker exec "${warm}" ps -u 1000 -o pid=,stat=,comm= | awk '$1 != 1 && $2 !~ /^Z/ && $3 != "ps"')
[[ -z "${left}" ]] || { echo "processes outlived the prewarm: ${left}" >&2; exit 1; }
if docker exec "${warm}" sh -c 'test -e /tmp/.X11-unix/X0 || test -e /tmp/.X0-lock || test -e /home/app/.config/chromium'; then
  echo "the prewarm left the X socket, lock or Chromium's profile" >&2
  exit 1
fi
docker exec -d "${warm}" /usr/local/bin/gregale-desktop start --resolution 800x600
started=$(date +%s%N)
docker exec "${warm}" /usr/local/bin/gregale-desktop wait --timeout 45
echo "ready after prewarm in $(( ($(date +%s%N) - started) / 1000000 )) ms"
size=$(docker exec "${warm}" /usr/local/bin/gregale-desktop size)
[[ "${size}" == 800x600 ]] || { echo "size after prewarm = ${size}, want 800x600" >&2; exit 1; }
(( $(docker exec "${warm}" /usr/local/bin/gregale-desktop screenshot | wc -c) > 4096 )) ||
  { echo "the desktop after prewarm is blank" >&2; exit 1; }
echo "sandbox-desktop smoke ok"
