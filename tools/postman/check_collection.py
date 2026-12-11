"""Run the Postman collection against the running stack, without Node or Newman.

A small approximation of Newman for this repo's collection. It runs requests in
order, honours collection/folder/request auth (bearer, basic, noauth), and
supports raw JSON, form-data and urlencoded bodies. It checks:

  - the expected status code (from `pm.response.to.have.status(N)`)
  - simple field assertions: `.to.eql("literal")` and `.to.eql(pm.collectionVariables.get(...))`
  - "contains our X" list assertions and "only published"

and captures variables set with `pm.collectionVariables.set("x", pm.response.json().a.b)`.
Other JavaScript assertions are NOT evaluated: run the collection in Postman or
with `make api-test` (Newman) for full coverage.

Usage: python3 tools/postman/check_collection.py COLLECTION ENVIRONMENT [FOLDER_PREFIX...]
"""
import base64
import json
import re
import sys
import time
import urllib.error
import urllib.request
import uuid
from urllib.parse import urlencode

coll = json.load(open(sys.argv[1]))
vars_ = {v["key"]: v["value"] for v in coll.get("variable", [])}
vars_.update({v["key"]: v["value"] for v in json.load(open(sys.argv[2]))["values"]})
only = sys.argv[3:]  # optional folder-name prefixes, e.g. "Flow 0" "Flow 1"
fails = 0


def sub(s):
    return re.sub(r"\{\{(\w+)\}\}", lambda m: str(vars_.get(m.group(1), m.group(0))), s)


def dig(j, path):
    for k in path.split("."):
        j = j.get(k) if isinstance(j, dict) else None
    return j


def scripts(item, listen):
    return "\n".join(sum((e["script"]["exec"] for e in item.get("event", []) if e["listen"] == listen), []))


def run(item, inherited_auth):
    global fails
    r = item["request"]
    pre, code = scripts(item, "prerequest"), scripts(item, "test")

    # Pre-request scripts used in the collection.
    for var, prefix in re.findall(r'set\("(\w+)", `([\w-]+)\+\$\{Date\.now\(\)\}@example\.com`\)', pre):
        vars_[var] = f"{prefix}+{int(time.time() * 1000)}@example.com"
    for var, src in re.findall(r'set\("(\w+)", pm\.collectionVariables\.get\("(\w+)"\)\.toUpperCase\(\)\)', pre):
        vars_[var] = vars_[src].upper()
    for var, src in re.findall(r'set\("(\w+)", pm\.collectionVariables\.get\("(\w+)"\)\);', pre):
        vars_[var] = vars_[src]

    auth = r.get("auth", inherited_auth)
    headers = {"X-Request-ID": str(uuid.uuid4())}
    if auth and auth["type"] == "bearer":
        headers["Authorization"] = "Bearer " + sub(auth["bearer"][0]["value"])
    if auth and auth["type"] == "basic":
        kv = {x["key"]: sub(x["value"]) for x in auth["basic"]}
        headers["Authorization"] = "Basic " + base64.b64encode(f'{kv["username"]}:{kv["password"]}'.encode()).decode()
    for k, src in re.findall(r'upsert\(\{ key: "([\w-]+)", value: pm\.collectionVariables\.get\("(\w+)"\) \}\)', pre):
        headers[k] = vars_.get(src, "")

    data, body = None, r.get("body")
    if body and body["mode"] == "raw":
        data = sub(body["raw"]).encode()
        json.loads(data)  # body must be valid JSON after substitution
        headers["Content-Type"] = "application/json"
    elif body and body["mode"] == "urlencoded":
        data = urlencode([(x["key"], sub(x["value"])) for x in body["urlencoded"]]).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    elif body and body["mode"] == "formdata":
        f = body["formdata"][0]
        content, b = open(f["src"], "rb").read(), "----b" + uuid.uuid4().hex
        data = (f"--{b}\r\nContent-Disposition: form-data; name=\"{f['key']}\"; filename=\"{f['src'].split('/')[-1]}\"\r\n"
                f"Content-Type: application/pdf\r\n\r\n").encode() + content + f"\r\n--{b}--\r\n".encode()
        headers["Content-Type"] = "multipart/form-data; boundary=" + b

    req = urllib.request.Request(sub(r["url"]["raw"]), data=data, method=r["method"], headers=headers)
    try:
        resp = urllib.request.urlopen(req)
        status, raw = resp.status, resp.read()
    except urllib.error.HTTPError as e:
        status, raw = e.code, e.read()
    except urllib.error.URLError as e:
        sys.exit(f"cannot reach {req.full_url}: {e.reason}. Is the stack running? Try `make up`.")

    ok = status == int(re.search(r"status\((\d+)\)", code).group(1))
    try:
        j = json.loads(raw) if raw else {}
    except ValueError:
        j = {}
    if ok:
        for var, path in re.findall(r'set\("(\w+)", pm\.response\.json\(\)\.([\w.]+)\)', code):
            vars_[var] = dig(j, path)
    for field, val in re.findall(r'json\(\)\.(\w+)\)\.to\.eql\("([^"]+)"\)', code):
        ok = ok and j.get(field) == val
    for field, var in re.findall(r'json\(\)\.([\w\[\]0-9.]+)\)\.to\.eql\(pm\.collectionVariables\.get\("(\w+)"\)\)', code):
        val = (j.get("items") or [{}])[0].get("actor_id") if field.startswith("items[0]") else j.get(field)
        ok = ok and val == vars_.get(var)
    m = re.search(r'items\.map\(i => i\.id\)\)\.to\.(not\.)?include\(pm\.collectionVariables\.get\("(\w+)"\)\)', code)
    if m:
        present = vars_.get(m.group(2)) in [i["id"] for i in j.get("items", [])]
        ok = ok and (present != bool(m.group(1)))
    if "only published" in code:
        ok = ok and all(i["status"] == "published" for i in j.get("items", []))

    fails += not ok
    print(f"{'PASS' if ok else 'FAIL'} {status} {item['name']}" + ("" if ok else f"  body={raw[:250]!r}"))


for folder in coll["item"]:
    if only and not any(folder["name"].startswith(p) for p in only):
        continue
    print("==", folder["name"])
    for it in folder["item"]:
        run(it, folder.get("auth", coll.get("auth")))
print("failures:", fails)
sys.exit(1 if fails else 0)
