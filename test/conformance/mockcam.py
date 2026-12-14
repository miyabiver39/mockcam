"""Helpers shared by the checks: SOAP with WS-UsernameToken and HTTP auth for /api/."""
import base64, datetime, hashlib, os, re, sys, urllib.error, urllib.request

# The defaults match the throwaway container described in README.md.
BASE = sys.argv[1] if len(sys.argv) > 1 else os.environ.get("MOCKCAM_URL", "http://127.0.0.1:28080")
USER = os.environ.get("MOCKCAM_USER", "admin")
PASS = os.environ.get("MOCKCAM_PASSWORD", "admin1234")
CONTAINER = os.environ.get("MOCKCAM_CONTAINER", "mockcam-conformance")


class ApiAuth(urllib.request.BaseHandler):
    """The management surface (REST, snapshots) needs HTTP authentication."""

    def http_request(self, req):
        if "/api/" in req.full_url:
            req.add_unredirected_header("Authorization", "Basic " + base64.b64encode(f"{USER}:{PASS}".encode()).decode())
        return req


urllib.request.install_opener(urllib.request.build_opener(ApiAuth))
NS = {
    "device": ("tds", "http://www.onvif.org/ver10/device/wsdl", "/onvif/device_service"),
    "media": ("trt", "http://www.onvif.org/ver10/media/wsdl", "/onvif/media_service"),
    "media2": ("tr2", "http://www.onvif.org/ver20/media/wsdl", "/onvif/media2_service"),
    "ptz": ("tptz", "http://www.onvif.org/ver20/ptz/wsdl", "/onvif/ptz_service"),
    "imaging": ("timg", "http://www.onvif.org/ver20/imaging/wsdl", "/onvif/imaging_service"),
    "deviceio": ("tmd", "http://www.onvif.org/ver10/deviceIO/wsdl", "/onvif/deviceio_service"),
    "events": ("tev", "http://www.onvif.org/ver10/events/wsdl", "/onvif/event_service"),
}
passed, failed = 0, []


def wsse(user, password):
    nonce = os.urandom(16)
    created = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    digest = base64.b64encode(hashlib.sha1(nonce + created.encode() + password.encode()).digest()).decode()
    return (
        '<s:Header><Security xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">'
        f'<UsernameToken><Username>{user}</Username>'
        '<Password Type="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest">'
        f'{digest}</Password><Nonce>{base64.b64encode(nonce).decode()}</Nonce>'
        f'<Created xmlns="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd">{created}</Created>'
        '</UsernameToken></Security></s:Header>'
    )


def soap(service, action, inner="", url=None, auth=(USER, PASS), ns=None):
    prefix, uri, path = NS[service]
    if ns:
        prefix, uri = ns
    body = (
        '<?xml version="1.0" encoding="UTF-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" '
        f'xmlns:tt="http://www.onvif.org/ver10/schema" xmlns:{prefix}="{uri}">'
        + (wsse(*auth) if auth else "")
        + f"<s:Body><{prefix}:{action}>{inner}</{prefix}:{action}></s:Body></s:Envelope>"
    )
    req = urllib.request.Request(url or BASE + path, body.encode(), {"Content-Type": "application/soap+xml"})
    try:
        with urllib.request.urlopen(req, timeout=20) as r:
            return r.status, r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def check(name, result, *want, status=200, absent=()):
    global passed
    code, text = result
    missing = [w for w in want if w not in text]
    present = [w for w in absent if w in text]
    if code == status and not missing and not present:
        passed += 1
    else:
        failed.append(f"{name}: HTTP {code} missing={missing} unexpected={present}\n    {text[-500:]}")
    return text


def first(pattern, text):
    m = re.search(pattern, text)
    return m.group(1) if m else ""


def rebase(url):
    return BASE + re.sub(r"^https?://[^/]+", "", url)


def d(a, inner="", **kw): return soap("device", a, inner, **kw)
def m(a, inner="", **kw): return soap("media", a, inner, **kw)
def m2(a, inner="", **kw): return soap("media2", a, inner, **kw)
def ptz(a, inner="", **kw): return soap("ptz", a, inner, **kw)
def img(a, inner="", **kw): return soap("imaging", a, inner, **kw)
def dio(a, inner="", **kw): return soap("deviceio", a, inner, **kw)
def ev(a, inner="", **kw): return soap("events", a, inner, **kw)


def pt(p, t="Profile_1"): return f"<{p}:ProfileToken>{t}</{p}:ProfileToken>"
def ct(p, t): return f"<{p}:ConfigurationToken>{t}</{p}:ConfigurationToken>"
