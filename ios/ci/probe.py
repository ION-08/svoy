import json, os, time, urllib.request, urllib.error, jwt
kid, iss = os.environ["ASC_KEY_ID"], os.environ["ASC_ISSUER_ID"]
key = open(os.path.expanduser(f"~/private_keys/AuthKey_{kid}.p8")).read()
tok = jwt.encode({"iss": iss, "iat": int(time.time()), "exp": int(time.time()) + 1000, "aud": "appstoreconnect-v1"}, key, algorithm="ES256", headers={"kid": kid, "typ": "JWT"})
def api(m, p, b=None):
    r = urllib.request.Request("https://api.appstoreconnect.apple.com" + p, method=m, data=json.dumps(b).encode() if b else None,
        headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(r) as x: return x.status, json.loads(x.read() or b"{}")
    except urllib.error.HTTPError as e: return e.code, json.loads(e.read() or b"{}")
st, d = api("GET", "/v1/certificates?limit=50")
for c in d.get("data", []):
    a = c["attributes"]; print("cert", c["id"], a.get("certificateType"), a.get("displayName"), a.get("expirationDate"))
st, d = api("POST", "/v1/profiles", {"data": {"type": "profiles", "attributes": {"name": "probe", "profileType": "IOS_APP_STORE"},
    "relationships": {"bundleId": {"data": {"type": "bundleIds", "id": "M557NGFZH6"}}, "certificates": {"data": [{"type": "certificates", "id": "XXXX"}]}}}})
print("profile-probe", st, json.dumps(d)[:300])
st, d = api("GET", "/v1/apps?filter[bundleId]=info.codix.svoy")
print("app", st, [x["id"] for x in d.get("data", [])])
