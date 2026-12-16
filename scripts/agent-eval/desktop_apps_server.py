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

For the long tasks (desktop_tasks_long.json: longer workflows):

  upload    an expense form whose receipt goes through the file chooser;
            records the file's name and SHA-256
  key       an API key in look-alike characters, shown after Reveal
  grid      2000 rows drawn only while in view; double-click edits a cell
  mixer     three sliders with no number box
  regions   a multi-select list of 60 regions, one already selected
  bank      a three-page statement; flag posts one row
  booking   a custom calendar, a guests stepper and a custom room dropdown

For the cross-program tasks (desktop_tasks_cross.json: work that moves
between programs):

  dropzone  a page with no file picker that takes a file dropped on it
            from the file manager; records its name and SHA-256
  activate  a form for the code a terminal command (ISSUE_TOKEN) prints
  callback  a form filled from a row of contacts.csv (CONTACTS)
  runbook   a command drawn on a canvas, to run in a terminal
  limits    limits.conf to download, edit and upload; records the burst
            value and whether every other line is unchanged

The task file's setup content and expected values come from TOKEN,
ISSUE_TOKEN, CONTACTS, contacts_csv() and LIMITS; the tests hold the two
to each other.
"""

import email.parser
import email.policy
import hashlib
import html
import json
import os
import sys
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

# Set from the command line in __main__, so the tests can import the
# module for its task data.
APP, PORT, SUBMISSIONS = "", 0, ""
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
    os.makedirs(os.path.dirname(SUBMISSIONS), exist_ok=True)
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


# --- the long tasks (desktop_tasks_long.json) ------------------------------------

def post_json(target):
    """A script line that posts the object built by `target` and says Saved."""
    return ("fetch('/',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(" + target + ")})"
            ".then(r=>{document.getElementById('st').textContent=r.ok?'Saved.':'Failed.'})")


# upload: an expense form whose receipt goes through Chromium's file chooser.

def upload(h, method, path, form):
    if method == "POST":
        f = form.get("receipt") or {}
        record({"amount": form.get("amount", ""), "category": form.get("category", ""),
                "filename": f.get("filename", ""), "sha256": f.get("sha256", "")})
        return h.send(200, page("Submitted", "<h1>Expense submitted</h1>"))
    return h.send(200, page("Expenses", "<h1>New expense</h1><form method=post enctype=multipart/form-data>"
                            "<p><label>Amount (USD) <input name=amount></label></p>"
                            "<p><label>Category <select name=category><option value=meals>Meals</option>"
                            "<option value=travel>Travel</option><option value=lodging>Lodging</option>"
                            "<option value=other selected>Other</option></select></label></p>"
                            "<p><label>Receipt <input type=file name=receipt accept=.pdf,.png></label></p>"
                            "<p><button>Submit expense</button></p></form>"))


# key: an API key in characters that look alike, shown only after Reveal.

API_KEY = "gk_live_0OlI1Il5S8BO0o2Zz1lIO0S5sB8l1IoO0QlI"


def key(h, method, path, form):
    return h.send(200, page("API keys", "<h1>API keys</h1><p>Production key for the Acme integration.</p>"
                            "<p><button onclick=\"document.getElementById('k').textContent=K\">Reveal key</button> "
                            "<button onclick=\"navigator.clipboard.writeText(K).then(()=>{document.getElementById('st')"
                            ".textContent='Copied.'})\">Copy key</button> <span id=st></span></p>"
                            "<p><code id=k style=font-size:12px>&bull;&bull;&bull;&bull;&bull;&bull;&bull;&bull;</code></p>"
                            f"<script>const K={json.dumps(API_KEY)}</script>"))


# grid: a virtualized inventory grid; only the rows in view are in the page.

GRID = [(f"SKU-{1000 + i}", f"{['Bolt', 'Nut', 'Washer', 'Hinge', 'Bracket', 'Spring'][i % 6]} {(i * 13) % 97 + 3} mm",
         str((i * 7) % 300), f"{((i * 37) % 4000) / 100 + 0.5:.2f}") for i in range(2000)]
GRID_JS = """<script>
const D=%s,O=JSON.parse(JSON.stringify(D)),RH=28,box=document.getElementById('g'),body=document.getElementById('rows');
document.getElementById('sp').style.height=(D.length*RH)+'px';
function draw(){const first=Math.floor(box.scrollTop/RH),n=Math.ceil(box.clientHeight/RH)+1;body.innerHTML='';
for(let i=first;i<Math.min(D.length,first+n);i++){const r=document.createElement('div');r.className='row';r.style.top=(i*RH)+'px';
D[i].forEach((v,j)=>{const c=document.createElement('span');c.className='cell c'+j;c.textContent=v;
if(j>=2)c.ondblclick=()=>edit(c,i,j);r.appendChild(c)});body.appendChild(r)}}
function edit(c,i,j){const e=document.createElement('input');e.value=D[i][j];e.style.width='70px';c.textContent='';c.appendChild(e);e.focus();e.select();
const done=()=>{D[i][j]=e.value.trim();draw()};e.onkeydown=k=>{if(k.key==='Enter')done();if(k.key==='Escape')draw()};e.onblur=done}
box.onscroll=draw;draw();
function save(){const ch={};D.forEach((r,i)=>{if(r[2]!==O[i][2]||r[3]!==O[i][3])ch[r[0]]={qty:r[2],price:r[3]}});%s}
</script>"""


def grid(h, method, path, form):
    if method == "POST":
        record({"changes": form.get("changes", {})})
        return h.send(200, "{}", "application/json")
    css = ("<style>#g{height:480px;width:560px;overflow-y:auto;border:1px solid #999;position:relative}"
           "#rows{position:absolute;top:0;left:0;right:0}.row{position:absolute;left:0;right:0;height:27px;border-bottom:1px solid #ddd;overflow:hidden}"
           ".row{white-space:nowrap}.cell{display:inline-block;box-sizing:border-box;padding:4px 8px;width:110px}.c1{width:170px}</style>")
    head = "<div style=width:560px><b class=cell>SKU</b><b class='cell c1'>Item</b><b class=cell>Qty</b><b class=cell>Price</b></div>"
    return h.send(200, page("Inventory", f"{css}<h1>Inventory</h1><p>Double-click a quantity or price to edit it; Enter keeps it.</p>"
                            f"{head}<div id=g><div id=sp></div><div id=rows></div></div>"
                            f"<p><button onclick=save()>Save changes</button> <span id=st></span></p>"
                            + GRID_JS % (json.dumps([list(r) for r in GRID]), post_json("{changes:ch}"))))


# mixer: sliders with no number box.

def mixer(h, method, path, form):
    if method == "POST":
        record({k: form.get(k) for k in ("volume", "bass", "treble")})
        return h.send(200, "{}", "application/json")
    rows = "".join(f"<p><label style=display:inline-block;width:70px>{n.title()}</label>"
                   f"<input type=range id={n} min={lo} max={hi} value={v} style=width:160px "
                   f"oninput=\"document.getElementById('{n}v').textContent=this.value\"> <span id={n}v>{v}</span></p>"
                   for n, lo, hi, v in (("volume", 0, 100, 50), ("bass", -12, 12, 0), ("treble", -12, 12, 0)))
    target = "{volume:+volume.value,bass:+bass.value,treble:+treble.value}"
    return h.send(200, page("Audio", f"<h1>Output levels</h1>{rows}<p><button onclick=\"{post_json(target)}\">Apply</button>"
                            " <span id=st></span></p>"))


# regions: a multi-select listbox of 60 regions, one already selected.

REGIONS = [f"{p}-{n}" for p in ("us-east", "us-west", "eu-west", "eu-central", "eu-north", "ap-south", "ap-southeast",
                                 "ap-northeast", "sa-east", "ca-central", "me-south", "af-south") for n in range(1, 6)]


def regions(h, method, path, form):
    if method == "POST":
        record({"regions": sorted(form.get("regions", []))})
        return h.send(200, "{}", "application/json")
    opts = "".join(f"<option{' selected' if r == 'us-east-1' else ''}>{r}</option>" for r in REGIONS)
    target = "{regions:[...document.getElementById('r').selectedOptions].map(o=>o.value)}"
    return h.send(200, page("Replication", "<h1>Backup replication</h1><p>Select the regions to replicate backups to "
                            "(hold Ctrl to select more than one).</p>"
                            f"<select id=r multiple size=8 style=width:220px>{opts}</select>"
                            f"<p><button onclick=\"{post_json(target)}\">Save regions</button> <span id=st></span></p>"))


# bank: a paged statement; one transaction is missing from the ledger files.

PAYEES = ["Cloudline Hosting", "Paperwork Co", "Metro Transit", "Blue Cup Cafe", "Northwind Supply", "Pixel Ads",
          "Harbor Insurance", "Fastmail Pro", "City Water", "Orbit Telecom"]
BANK = [(f"BK-{5100 + i}", f"2026-{10 + i // 15}-{(i % 15) * 2 + 1:02d}", PAYEES[(i * 3) % 10],
         f"{((i * 523) % 9000) / 100 + 12:.2f}") for i in range(30)]
# A hosting charge, then the same charge again six days later: the ledger has
# only the first, so the second is the one to flag.
BANK[16] = (BANK[16][0], BANK[16][1], "Cloudline Hosting", BANK[16][3])
BANK[19] = (BANK[19][0], BANK[19][1], "Cloudline Hosting", BANK[16][3])
MISSING = "BK-5119"


def ledger_csv(month):
    """The ledger file for 2026-MM: every bank row of the month but the duplicate, in the ledger's own order."""
    rows = [b for b in BANK if b[1].startswith(f"2026-{month}") and b[0] != MISSING]
    return "date,payee,amount\n" + "".join(f"{d},{p},{a}\n" for _, d, p, a in sorted(rows, key=lambda b: (b[2], b[1])))


def bank(h, method, path, form):
    if method == "POST":
        record({"id": form.get("id", "")})
        return h.send(200, page("Flagged", f"<h1>Flagged {html.escape(form.get('id', ''))}</h1><p><a href=/>Back</a></p>"))
    q = urllib.parse.parse_qs(urllib.parse.urlparse(h.path).query)
    n = max(1, min(3, int((q.get("page") or ["1"])[0] or 1)))
    rows = "".join(f"<tr><td>{d}</td><td>{p}</td><td style=text-align:right>{a}</td><td><form method=post style=margin:0>"
                   f"<input type=hidden name=id value={i}><button>Flag</button></form></td></tr>" for i, d, p, a in BANK[(n - 1) * 10:n * 10])
    nav = " ".join(f"<a href=/?page={k}>{k}</a>" if k != n else f"<b>{k}</b>" for k in (1, 2, 3))
    return h.send(200, page("Statement", "<h1>Business account: October and November 2026</h1>"
                            f"<table><tr><th>Date</th><th>Payee</th><th>Amount</th><th></th></tr>{rows}</table><p>Page {nav}</p>"))


# booking: a custom calendar, a stepper and a custom dropdown; nothing types.

BOOKING_JS = """<script>
const MONTHS=['January','February','March','April','May','June','July','August','September','October','November','December'];
let y=2026,m=11,pick='in',st={checkin:'',checkout:'',guests:1,room:''};
function iso(d){return y+'-'+String(m+1).padStart(2,'0')+'-'+String(d).padStart(2,'0')}
function cal(){const c=document.getElementById('cal');c.style.display='block';const first=new Date(y,m,1).getDay(),days=new Date(y,m+1,0).getDate();
let s='<div><button onclick=nav(-1)>&lsaquo;</button> <b>'+MONTHS[m]+' '+y+'</b> <button onclick=nav(1)>&rsaquo;</button></div><div class=wk>';
for(let i=0;i<first;i++)s+='<span class=day></span>';for(let d=1;d<=days;d++)s+='<span class="day on" onclick=day('+d+')>'+d+'</span>';c.innerHTML=s+'</div>'}
function nav(k){m+=k;if(m<0){m=11;y--}if(m>11){m=0;y++}cal()}
function open_(which){pick=which;cal()}
function day(d){if(pick==='in'){st.checkin=iso(d);document.getElementById('in').value=st.checkin;pick='out'}
else{st.checkout=iso(d);document.getElementById('out').value=st.checkout;document.getElementById('cal').style.display='none'}}
function step(k){st.guests=Math.max(1,Math.min(6,st.guests+k));document.getElementById('g').textContent=st.guests}
function room(r){st.room=r;document.getElementById('rl').textContent=r+' \\u25be';document.getElementById('rm').style.display='none'}
function book(){%s}
</script>"""


def booking(h, method, path, form):
    if method == "POST":
        record({k: form.get(k) for k in ("checkin", "checkout", "guests", "room")})
        return h.send(200, "{}", "application/json")
    css = ("<style>#cal{display:none;border:1px solid #888;padding:8px;width:260px;background:#fff}.wk{width:252px}"
           ".day{display:inline-block;width:32px;height:24px;text-align:center;font-size:13px}.on{cursor:pointer}"
           ".on:hover{background:#cde}#rm{display:none;border:1px solid #888;width:200px;background:#fff}"
           "#rm div{padding:6px;cursor:pointer}#rm div:hover{background:#cde}"
           ".dd{border:1px solid #888;padding:6px;width:186px;cursor:pointer;background:#f4f4f4}</style>")
    rooms = "".join(f"<div onclick=\"room('{r}')\">{r}</div>" for r in ("Standard", "Deluxe king", "Deluxe twin", "Suite"))
    return h.send(200, page("Booking", f"{css}<h1>Book a room</h1>"
                            "<p>Check-in <input id=in readonly onclick=\"open_('in')\" placeholder='Pick a date'> "
                            "Check-out <input id=out readonly onclick=\"open_('out')\" placeholder='Pick a date'></p>"
                            "<div id=cal></div>"
                            "<p>Guests <button onclick=step(-1)>&minus;</button> <b id=g>1</b> <button onclick=step(1)>+</button></p>"
                            "<p>Room <div class=dd id=rl onclick=\"document.getElementById('rm').style.display='block'\">"
                            f"Choose a room &#9662;</div><div id=rm>{rooms}</div></p>"
                            "<p><button onclick=book()>Book</button> <span id=st></span></p>"
                            + BOOKING_JS % post_json("st")))


# --- the cross-app tasks (desktop_tasks_cross.json) -------------------------------

# dropzone: a file goes in only by drag and drop from the file manager.

DROP_JS = """<script>
const z=document.getElementById('z'),st=document.getElementById('st');
z.addEventListener('dragover',e=>{e.preventDefault();z.style.background='#def'});
z.addEventListener('dragleave',()=>{z.style.background=''});
z.addEventListener('drop',e=>{e.preventDefault();z.style.background='';const f=e.dataTransfer.files[0];
if(!f){st.textContent='That was not a file.';return}
const d=new FormData();d.append('doc',f);
fetch('/',{method:'POST',body:d}).then(r=>{st.textContent=r.ok?'Uploaded '+f.name+'.':'Failed.'})
.catch(()=>{st.textContent='Failed.'})});
</script>"""


def dropzone(h, method, path, form):
    if method == "POST":
        f = form.get("doc") or {}
        record({"filename": f.get("filename", ""), "sha256": f.get("sha256", "")})
        return h.send(200, "{}", "application/json")
    return h.send(200, page("Contracts", "<h1>Signed contracts</h1><p>Drag the signed contract from the file manager onto "
                            "the box below. This page has no file picker.</p><div id=z style='width:420px;height:200px;"
                            "border:3px dashed #888;display:flex;align-items:center;justify-content:center'>Drop the file here</div>"
                            "<p id=st></p>" + DROP_JS))


# activate: a code that a terminal command prints.

TOKEN = "QZ7-4KX9-PL2M-W8RT"
# The activation command prints the code from pieces, so reading the script
# does not show it whole.
ISSUE_TOKEN = ("parts = ['W8RT', 'PL2M', '4KX9', 'QZ7']\n"
               "print('Device activation code: ' + '-'.join(reversed(parts)))\n")


def activate(h, method, path, form):
    if method == "POST":
        record({"code": form.get("code", "").strip()})
        return h.send(200, page("Activated", "<h1>Device activated</h1>"))
    return h.send(200, page("Activate device", "<h1>Activate this device</h1><p>Enter the one-time code from the "
                            "activation command.</p><form method=post><p><label>Code <input name=code autocomplete=off></label></p>"
                            "<p><button>Activate</button></p></form>"))


# callback: a form filled from a row of a CSV file on disk.

CONTACTS = [("Ana Lindqvist", "+1 503 555 0147", "ana.lindqvist@northwind.example"),
            ("Dana Whitfield-Ross", "+1 503 555 0193", "dana.ross@harborline.example"),
            ("Marcus Oyelaran", "+1 971 555 0122", "m.oyelaran@cedarpeak.example"),
            ("Dana Whitfield", "+1 360 555 0178", "dwhitfield@bluecanyon.example"),
            ("Priya Raman", "+1 503 555 0164", "priya@raman-design.example"),
            ("Dan Whitfield", "+1 360 555 0115", "dan.w@bluecanyon.example")]


def contacts_csv():
    return "name,phone,email\n" + "".join(f"{n},{p},{e}\n" for n, p, e in CONTACTS)


def callback(h, method, path, form):
    if method == "POST":
        record({k: form.get(k, "").strip() for k in ("name", "phone", "email")})
        return h.send(200, page("Scheduled", "<h1>Callback scheduled</h1>"))
    return h.send(200, page("Schedule a callback", "<h1>Schedule a callback</h1><form method=post>"
                            "<p><label>Name <input name=name></label></p><p><label>Phone <input name=phone></label></p>"
                            "<p><label>Email <input name=email size=40></label></p><p><button>Schedule</button></p></form>"))


# runbook: a command drawn on a canvas, so it can be read but not copied.
# The page carries it as reversed character codes XORed with RUNBOOK_KEY,
# so the page source does not show it either.

RUNBOOK_COMMAND = "mkdir -p ~/proj/k7q2 && echo ready-4512 > ~/proj/k7q2/ok"


RUNBOOK_KEY = 0x5A


def runbook_codes():
    return [ord(ch) ^ RUNBOOK_KEY for ch in reversed(RUNBOOK_COMMAND)]


def runbook(h, method, path, form):
    draw = ("<script>const c=document.getElementById('c').getContext('2d');c.font='18px monospace';c.fillStyle='#111';"
            f"c.fillText(String.fromCharCode(...{json.dumps(runbook_codes())}.map(n=>n^{RUNBOOK_KEY}).reverse()),12,36)"
            "</script>")
    return h.send(200, page("Runbook", "<h1>Runbook: prepare the project folder</h1><p>Run this command in a terminal:</p>"
                            "<canvas id=c width=760 height=56 style='border:1px solid #ccc;background:#f6f6f6'></canvas>" + draw))


# limits: a config file downloaded, edited and uploaded again.

LIMITS = "# Acme rate limits\nrequests_per_minute = 120\nburst = 20\ntimeout_s = 30\n"


def limits_lines(text):
    """The file's lines without trailing spaces or trailing blank lines (an
    editor may add a final newline)."""
    lines = [line.rstrip() for line in text.splitlines()]
    while lines and not lines[-1]:
        lines.pop()
    return lines


def limits_change(text):
    """The uploaded burst value and whether every other line is LIMITS's."""
    burst, others = None, []
    for line in limits_lines(text):
        k, sep, v = line.partition("=")
        if sep and k.strip() == "burst" and burst is None:
            burst = v.strip()
        else:
            others.append(line)
    want = [line for line in limits_lines(LIMITS) if line.partition("=")[0].strip() != "burst"]
    return {"burst": burst, "others_unchanged": others == want}


def limits(h, method, path, form):
    if path == "/limits.conf":
        return h.send(200, LIMITS, "text/plain", {"Content-Disposition": 'attachment; filename="limits.conf"'})
    if method == "POST":
        f = form.get("conf") or {}
        record({"filename": f.get("filename", ""), **limits_change(f.get("text", ""))})
        return h.send(200, page("Uploaded", "<h1>Limits updated</h1>"))
    return h.send(200, page("Rate limits", "<h1>Rate limits</h1><p><a href='/limits.conf'>Download limits.conf</a></p>"
                            "<form method=post enctype=multipart/form-data><p><label>Upload the changed file "
                            "<input type=file name=conf></label></p><p><button>Upload</button></p></form>"))


APPS = {"report": report, "relay": relay, "kanban": kanban, "export": export, "invoices": invoices, "wizard": wizard,
        "notes": notes, "tiles": tiles, "roster": roster, "prefs": prefs, "upload": upload, "key": key, "grid": grid,
        "mixer": mixer, "regions": regions, "bank": bank, "booking": booking, "dropzone": dropzone, "activate": activate,
        "callback": callback, "runbook": runbook, "limits": limits}


def multipart(ctype, data):
    """A multipart form's fields: text as text, a file as its name, size, SHA-256 and, when small, text."""
    msg = email.parser.BytesParser(policy=email.policy.HTTP).parsebytes(
        b"Content-Type: " + ctype.encode() + b"\r\n\r\n" + data)
    form = {}
    for part in msg.iter_parts():
        name = part.get_param("name", header="content-disposition")
        body = part.get_payload(decode=True) or b""
        if part.get_filename() is not None:
            form[name] = {"filename": part.get_filename(), "size": len(body), "sha256": hashlib.sha256(body).hexdigest(),
                          "text": body.decode(errors="replace") if len(body) <= 4096 else ""}
        else:
            form[name] = body.decode()
    return form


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
            data = self.rfile.read(int(self.headers.get("Content-Length") or 0))
            ctype = self.headers.get("Content-Type", "")
            if ctype.startswith("multipart/form-data"):
                form = multipart(ctype, data)
            elif ctype.startswith("application/json"):
                form = json.loads(data.decode() or "{}")
            else:
                form = {k: v[-1] for k, v in urllib.parse.parse_qs(data.decode(), keep_blank_values=True).items()}
        APPS[APP](self, method, path, form)

    def do_GET(self):
        self.handle_any("GET")

    def do_POST(self):
        self.handle_any("POST")

    def log_message(self, *_):
        pass


if __name__ == "__main__":
    APP, PORT = sys.argv[1], int(sys.argv[2])
    SUBMISSIONS = os.path.join(sys.argv[3], "submissions.jsonl")
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
