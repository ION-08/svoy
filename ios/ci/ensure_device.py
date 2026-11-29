# Registers a placeholder device so Xcode automatic signing can create the
# development profile it needs for `archive`. Export then re-signs for App Store.
import json, os, sys, time, urllib.request, urllib.error
import jwt  # pyjwt

kid, iss = os.environ["ASC_KEY_ID"], os.environ["ASC_ISSUER_ID"]
key = open(os.path.expanduser(f"~/private_keys/AuthKey_{kid}.p8")).read()
tok = jwt.encode({"iss": iss, "iat": int(time.time()), "exp": int(time.time()) + 1000, "aud": "appstoreconnect-v1"},
                 key, algorithm="ES256", headers={"kid": kid, "typ": "JWT"})

def api(method, path, body=None):
    req = urllib.request.Request("https://api.appstoreconnect.apple.com" + path, method=method,
                                 data=json.dumps(body).encode() if body else None,
                                 headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"{}")

st, d = api("GET", "/v1/devices?filter[platform]=IOS&limit=5")
print("devices:", st, len(d.get("data", [])))
if d.get("data"):
    sys.exit(0)
st, d = api("POST", "/v1/devices", {"data": {"type": "devices", "attributes": {
    "name": "Svoy CI placeholder", "platform": "IOS", "udid": "00008110-0011223344556677"}}})
print("register:", st, json.dumps(d)[:300])

for path in ["/v1/users?limit=3", "/v1/certificates?limit=10", "/v1/bundleIds?filter[identifier]=info.codix.svoy", "/v1/profiles?limit=5"]:
    st, d = api("GET", path)
    print(path, st, json.dumps(d)[:400])
