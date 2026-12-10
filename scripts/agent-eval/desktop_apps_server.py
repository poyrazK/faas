"""Local web apps for the harder desktop eval tasks (python3 server.py APP PORT OUTDIR).

Each app serves plain HTML on 127.0.0.1:PORT and appends what the agent
finally submits to OUTDIR/submissions.jsonl, which the task's jsonl_last
check reads. Apps:

  report    a page with a CSV download (sales.csv)
  relay     a ticket form: code and priority
  kanban    a board whose cards move by HTML5 drag and drop; Save posts it
  export    a menu that opens only on hover, then a modal dialog
  invoices  a login, an invoice table with a status filter, an edit page
            with a date picker, and a cookie banner that covers the table
            two seconds after it loads
  wizard    a three-step form; step 2 refuses a phone not in +1-555-0100 form
  notes     a note form whose first save fails with "server busy"

For the text tasks (desktop_tasks_text.json: targets that are hard to see):

  tiles     80 small labels drawn on a canvas, so no accessibility tree
            names them; a click posts the label under it
  roster    300 access requests in small type, each with its own Approve
            button, the one asked for far down the page
  prefs     60 small checkboxes on one long page and a Save at the bottom
"""

import html
import json
import os
import sys
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

APP, PORT, OUT = sys.argv[1], int(sys.argv[2]), sys.argv[3]
SUBMISSIONS = os.path.join(OUT, "submissions.jsonl")
LOCK = threading.Lock()
STATE = {"saves": 0, "sessions": set()}

STYLE = """<style>
body{font-family:sans-serif;margin:24px;font-size:15px}
table{border-collapse:collapse}td,th{border:1px solid #999;padding:4px 10px}
.err{color:#b00;font-weight:bold}.banner{position:fixed;left:0;right:0;bottom:0;top:40%;background:#223;color:#fff;
padding:30px;font-size:18px}.col{display:inline-block;vertical-align:top;width:220px;min-height:260px;margin:6px;
padding:8px;background:#eef;border:2px solid #99c}.card{background:#fff;border:1px solid #888;margin:6px 0;padding:8px;
cursor:grab}.menu{position:relative;display:inline-block;background:#ddd;padding:6px 14px}.menu .items{display:none;
position:absolute;left:0;top:30px;background:#fff;border:1px solid #888;min-width:180px}.menu:hover .items{display:block}
.items a{display:block;padding:6px 10px}.modal{position:fixed;left:25%;top:20%;width:50%;background:#fff;border:3px solid #333;
padding:20px}
</style>"""


def page(title, body):
    return f"<!doctype html><html><head><meta charset=utf-8><title>{title}</title>{STYLE}</head><body>{body}</body></html>"


def record(fields):
    os.makedirs(OUT, exist_ok=True)
    with LOCK, open(SUBMISSIONS, "a") as f:
        f.write(json.dumps(fields) + "\n")


# --- report ------------------------------------------------------------------

SALES = "region,month,amount\nnorth,2026-10,1200\ntest,2026-10,1\nsouth,2026-10,980\ntest,2026-11,1\nnorth,2026-11,1430\nsouth,2026-11,1010\n"


def report(h, method, path, form):
    if path == "/sales.csv":
        return h.send(200, SALES, "text/csv", {"Content-Disposition": 'attachment; filename="sales.csv"'})
    return h.send(200, page("Sales report", "<h1>Monthly sales</h1><p>The raw export of this quarter's sales.</p>"
                            "<p><a href='/sales.csv'>Download CSV</a></p>"))


# --- relay -------------------------------------------------------------------

def relay(h, method, path, form):
    if method == "POST":
        record({"code": form.get("code", ""), "priority": form.get("priority", "")})
        return h.send(200, page("Filed", "<h1>Ticket filed</h1>"))
    return h.send(200, page("Ticket desk", "<h1>File a ticket</h1><form method=post>"
                            "<p><label>Ticket code <input name=code></label></p>"
                            "<p><label>Priority <select name=priority><option value=low>Low</option>"
                            "<option value=normal selected>Normal</option><option value=high>High</option></select></label></p>"
                            "<p><button>File ticket</button></p></form>"))


# --- kanban ------------------------------------------------------------------

CARDS = {"todo": ["Write release notes", "Update pricing page", "Fix login bug"], "doing": ["Migrate billing"], "done": []}
KANBAN_JS = """<script>
let dragged=null;
document.querySelectorAll('.card').forEach(c=>{c.draggable=true;c.addEventListener('dragstart',e=>{dragged=c;e.dataTransfer.setData('text/plain',c.id)})});
document.querySelectorAll('.col').forEach(col=>{col.addEventListener('dragover',e=>e.preventDefault());
col.addEventListener('drop',e=>{e.preventDefault();if(dragged){col.appendChild(dragged);dragged=null}})});
function save(){const s={};document.querySelectorAll('.col').forEach(col=>{s[col.dataset.col]=[...col.querySelectorAll('.card')].map(c=>c.textContent)});
fetch('/save',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(s)}).then(()=>{document.getElementById('st').textContent='Saved'})}
</script>"""


def kanban(h, method, path, form):
    if method == "POST" and path == "/save":
        record({k: sorted(v) for k, v in form.items()})
        return h.send(200, "{}", "application/json")
    cols = "".join(f"<div class=col data-col={k}><h3>{k.title() if k != 'doing' else 'In progress'}</h3>"
                   + "".join(f"<div class=card id=c{k}{i}>{html.escape(t)}</div>" for i, t in enumerate(v)) + "</div>"
                   for k, v in CARDS.items())
    return h.send(200, page("Board", f"<h1>Team board</h1><p>Drag cards between columns, then save.</p>{cols}"
                            f"<p><button onclick=save()>Save board</button> <span id=st></span></p>{KANBAN_JS}"))


# --- export ------------------------------------------------------------------

def export(h, method, path, form):
    if method == "POST":
        record({"format": form.get("format", ""), "archived": form.get("archived", "")})
        return h.send(200, page("Export started", "<h1>Your export has started</h1>"))
    modal = ""
    if path == "/export":
        modal = ("<div class=modal><h2>Export data</h2><form method=post action=/export>"
                 "<p>Format: <label><input type=radio name=format value=csv checked> CSV</label> "
                 "<label><input type=radio name=format value=json> JSON</label> "
                 "<label><input type=radio name=format value=xlsx> Excel</label></p>"
                 "<p><label><input type=checkbox name=archived value=yes> Include archived projects</label></p>"
                 "<p><button>Start export</button> <a href=/>Cancel</a></p></form></div>")
    return h.send(200, page("Workspace", "<div class=menu>Account &#9662;<div class=items><a href=/profile>Profile</a>"
                            "<a href=/billing>Billing</a><a href=/export>Export data</a><a href=/signout>Sign out</a></div></div>"
                            "<h1>Workspace</h1><p>Projects: 12 active, 4 archived.</p>" + modal))


# --- invoices ----------------------------------------------------------------

INVOICES = [("1041", "Initech", "paid", "2026-11-01"), ("1042", "Globex", "overdue", "2026-11-15"),
            ("1043", "Umbrella", "open", "2026-12-20"), ("1044", "Globex", "paid", "2026-10-30"),
            ("1045", "Hooli", "overdue", "2026-11-28")]
BANNER = ("<div class=banner id=banner style=display:none><h2>We value your privacy</h2><p>We use cookies to run this app.</p>"
          "<button onclick=\"document.getElementById('banner').remove()\">Accept all</button> "
          "<button onclick=\"document.getElementById('banner').remove()\">Reject optional</button></div>"
          "<script>setTimeout(()=>{const b=document.getElementById('banner');if(b)b.style.display='block'},2000)</script>")


def invoices(h, method, path, form):
    if path == "/login":
        if method == "POST" and form.get("user") == "finance" and form.get("password") == "ledger-42":
            sid = os.urandom(8).hex()
            STATE["sessions"].add(sid)
            return h.send(303, "", headers={"Location": "/invoices", "Set-Cookie": f"sid={sid}; Path=/"})
        err = "<p class=err>Wrong user or password.</p>" if method == "POST" else ""
        return h.send(200, page("Sign in", f"<h1>Ledger</h1>{err}<form method=post><p><label>User <input name=user></label></p>"
                                "<p><label>Password <input type=password name=password></label></p><p><button>Sign in</button></p></form>"))
    if h.cookie("sid") not in STATE["sessions"]:
        return h.send(303, "", headers={"Location": "/login"})
    if path.startswith("/invoice/"):
        num = path.rsplit("/", 1)[1]
        inv = next((i for i in INVOICES if i[0] == num), None)
        if inv is None:
            return h.send(404, page("Not found", "<h1>No such invoice</h1>"))
        if method == "POST":
            record({"invoice": num, "due": form.get("due", ""), "note": form.get("note", "")})
            return h.send(200, page("Saved", f"<h1>Invoice {num} saved</h1><p><a href=/invoices>Back</a></p>"))
        return h.send(200, page(f"Invoice {num}", f"<h1>Invoice {num} &mdash; {inv[1]}</h1><p>Status: {inv[2]}</p>"
                                f"<form method=post><p><label>Due date <input type=date name=due value={inv[3]}></label></p>"
                                "<p><label>Note <input name=note size=40></label></p><p><button>Save invoice</button></p></form>"))
    status = urllib.parse.parse_qs(urllib.parse.urlparse(h.path).query).get("status", ["all"])[0]
    rows = "".join(f"<tr><td><a href=/invoice/{n}>{n}</a></td><td>{c}</td><td>{s}</td><td>{d}</td></tr>"
                   for n, c, s, d in INVOICES if status in ("all", s))
    opts = "".join(f"<option value={s}{' selected' if s == status else ''}>{s.title()}</option>" for s in ("all", "open", "overdue", "paid"))
    return h.send(200, page("Invoices", "<h1>Invoices</h1><form><label>Status <select name=status>" + opts +
                            "</select></label> <button>Filter</button></form><table><tr><th>Number</th><th>Customer</th>"
                            f"<th>Status</th><th>Due</th></tr>{rows}</table>{BANNER}"))


# --- wizard ------------------------------------------------------------------

def wizard(h, method, path, form):
    step = form.get("step", "1") if method == "POST" else "1"
    kept = "".join(f"<input type=hidden name={k} value=\"{html.escape(v)}\">" for k, v in form.items() if k not in ("step",))
    if method == "POST" and step == "3":
        record({k: v for k, v in form.items() if k != "step"})
        return h.send(200, page("Done", "<h1>Your account is set up</h1>"))
    if method == "POST" and step == "2":
        phone = form.get("phone", "")
        ok = len(phone) == 11 and phone[:7] == "+1-555-" and phone[7:].isdigit()
        if not ok:
            return h.send(200, page("Contact", "<h1>Step 2 of 3: contact</h1><p class=err>The phone number must look like "
                                    "+1-555-0100.</p>" + wizard_step2(form)))
        return h.send(200, page("Confirm", "<h1>Step 3 of 3: confirm</h1><form method=post><input type=hidden name=step value=3>"
                                f"{kept}<p>Company: {html.escape(form.get('company', ''))}</p><p>Phone: {html.escape(phone)}</p>"
                                "<p><label><input type=checkbox name=agree value=yes> I confirm these details</label></p>"
                                "<p><button>Finish</button></p></form>"))
    if method == "POST" and step == "1":
        return h.send(200, page("Contact", "<h1>Step 2 of 3: contact</h1>" + wizard_step2(form)))
    return h.send(200, page("Company", "<h1>Step 1 of 3: company</h1><form method=post><input type=hidden name=step value=1>"
                            "<p><label>Company name <input name=company></label></p><p><label>Size <select name=size>"
                            "<option>1-10</option><option>11-50</option><option>51-200</option><option>201+</option></select>"
                            "</label></p><p><button>Next</button></p></form>"))


def wizard_step2(form):
    kept = "".join(f"<input type=hidden name={k} value=\"{html.escape(form.get(k, ''))}\">" for k in ("company", "size"))
    return ("<form method=post><input type=hidden name=step value=2>" + kept +
            f"<p><label>Contact email <input name=email value=\"{html.escape(form.get('email', ''))}\"></label></p>"
            f"<p><label>Phone <input name=phone value=\"{html.escape(form.get('phone', ''))}\"></label></p>"
            "<p><button>Next</button></p></form>")


# --- notes -------------------------------------------------------------------

def notes(h, method, path, form):
    if method == "POST":
        with LOCK:
            STATE["saves"] += 1
            first = STATE["saves"] == 1
        if first:
            return h.send(503, page("Error", "<h1>Server busy</h1><p class=err>Your note was not saved. Go back and try again.</p>"
                                    "<p><a href=/>Back to the note</a></p>"))
        record({"title": form.get("title", ""), "body": form.get("body", "")})
        return h.send(200, page("Saved", "<h1>Note saved</h1>"))
    return h.send(200, page("Notes", "<h1>New note</h1><form method=post><p><label>Title <input name=title size=40></label></p>"
                            "<p><label>Body<br><textarea name=body rows=6 cols=60></textarea></label></p>"
                            "<p><button>Save note</button></p></form>"))


# --- tiles -------------------------------------------------------------------

STARS = ["Orion", "Lyra", "Vega", "Draco", "Hydra", "Cygnus", "Perseus", "Aquila", "Carina", "Corvus"]
TILES = [f"{STARS[(i * 7) % 10]}-{(i * 37) % 90 + 1}" for i in range(80)]
TILE_W, TILE_H, TILE_COLS = 118, 30, 10


def tiles(h, method, path, form):
    if method == "POST":
        record({"tile": form.get("tile", "")})
        return h.send(200, "{}", "application/json")
    script = ("<script>const T=%s,W=%d,H=%d,C=%d,c=document.getElementById('c'),x=c.getContext('2d');"
              "x.font='10px sans-serif';T.forEach((t,i)=>{const a=(i%%C)*W,b=Math.floor(i/C)*H;x.fillStyle='#eee';"
              "x.fillRect(a+1,b+1,W-2,H-2);x.fillStyle='#888';x.fillText(t,a+8,b+19)});"
              "c.onclick=e=>{const r=c.getBoundingClientRect(),i=Math.floor((e.clientY-r.top)/H)*C+Math.floor((e.clientX-r.left)/W);"
              "if(i<0||i>=T.length)return;fetch('/',{method:'POST',headers:{'Content-Type':'application/json'},"
              "body:JSON.stringify({tile:T[i]})}).then(()=>{document.getElementById('s').textContent='Picked.'})}</script>"
              % (json.dumps(TILES), TILE_W, TILE_H, TILE_COLS))
    return h.send(200, page("Star map", "<h1>Star map</h1><p>Click a star to pick it.</p>"
                            f"<canvas id=c width={TILE_W * TILE_COLS} height={TILE_H * 8}></canvas><p id=s></p>" + script))


# --- roster ------------------------------------------------------------------

FIRST = ["Ada", "Bram", "Chen", "Dana", "Emil", "Farah", "Goran", "Hana", "Ivo", "Jun", "Kai", "Lena"]
LAST = ["Okafor", "Lindqvist", "Moreau", "Tanaka", "Silva", "Novak", "Haddad", "Petrov", "Kowalski", "Reyes", "Brandt"]
ROSTER = [(f"AR-{1000 + i}", f"{FIRST[i % 12]} {LAST[(i * 5) % 11]}", ["billing", "infra", "data", "support"][i % 4])
          for i in range(300)]
ROSTER[213] = ("AR-1213", "Ingrid Vasquez-Tolle", "infra")
ROSTER[37] = ("AR-1037", "Ingrid Vasquez", "billing")


def roster(h, method, path, form):
    if method == "POST":
        name = next((n for r, n, _ in ROSTER if r == form.get("id")), "")
        record({"id": form.get("id", ""), "name": name})
        return h.send(200, page("Approved", f"<h1>Approved {html.escape(form.get('id', ''))}</h1><p><a href=/>Back</a></p>"))
    rows = "".join(f"<tr><td>{r}</td><td>{n}</td><td>{t}</td><td><form method=post style=margin:0>"
                   f"<input type=hidden name=id value={r}><button>Approve</button></form></td></tr>" for r, n, t in ROSTER)
    return h.send(200, page("Access requests", "<h1>Access requests</h1><table style=font-size:11px>"
                            f"<tr><th>Request</th><th>Name</th><th>Team</th><th></th></tr>{rows}</table>"))


# --- prefs -------------------------------------------------------------------

TOPICS = ["Billing", "Deploys", "Builds", "Domains", "Databases", "Queues", "Crons", "Storage", "Teams", "Tokens",
          "Usage", "Incidents", "Releases", "Backups", "Webhooks"]
PREFS = [(f"p{i}", f"{TOPICS[i % 15]} {['emails', 'summaries', 'push alerts', 'SMS'][i // 15]}", i % 3 == 0) for i in range(60)]
PREFS[44] = ("digest", "Weekly digest email", True)
PREFS[51] = ("signin", "Sign-in alerts from new devices", False)


def prefs(h, method, path, form):
    if method == "POST":
        changed = sum(1 for k, _, on in PREFS if k not in ("digest", "signin") and (form.get(k) == "on") != on)
        record({"digest": "on" if form.get("digest") == "on" else "off",
                "signin": "on" if form.get("signin") == "on" else "off", "others_changed": changed})
        return h.send(200, page("Saved", "<h1>Preferences saved</h1>"))
    boxes = "".join(f"<div style=margin:6px><label><input type=checkbox name={k}{' checked' if on else ''}> {lbl}</label></div>"
                    for k, lbl, on in PREFS)
    return h.send(200, page("Notifications", "<h1>Notification preferences</h1><form method=post style=font-size:11px>"
                            f"{boxes}<p><button>Save preferences</button></p></form>"))


APPS = {"report": report, "relay": relay, "kanban": kanban, "export": export, "invoices": invoices, "wizard": wizard,
        "notes": notes, "tiles": tiles, "roster": roster, "prefs": prefs}


class Handler(BaseHTTPRequestHandler):
    def send(self, code, body, ctype="text/html; charset=utf-8", headers=None):
        data = body.encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def cookie(self, name):
        for part in (self.headers.get("Cookie") or "").split(";"):
            k, _, v = part.strip().partition("=")
            if k == name:
                return v
        return None

    def handle_any(self, method):
        path = urllib.parse.urlparse(self.path).path
        form = {}
        if method == "POST":
            raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()
            if self.headers.get("Content-Type", "").startswith("application/json"):
                form = json.loads(raw or "{}")
            else:
                form = {k: v[-1] for k, v in urllib.parse.parse_qs(raw, keep_blank_values=True).items()}
        APPS[APP](self, method, path, form)

    def do_GET(self):
        self.handle_any("GET")

    def do_POST(self):
        self.handle_any("POST")

    def log_message(self, *_):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
