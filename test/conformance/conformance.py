"""Exercise every mandatory Profile S / Profile T operation against a running MockCam.

Destructive: it ends with a reboot and a factory default.
"""
import base64, datetime, http.server, os, re, sys, threading, urllib.error, urllib.request

import mockcam
from mockcam import (BASE, NS, PASS, USER, check, ct, d, dio, ev, failed, first, img,
                     m, m2, ptz, pt, rebase, soap, wsse)

# --- authentication ----------------------------------------------------------
check("pre-auth GetSystemDateAndTime", d("GetSystemDateAndTime", auth=None), "UTCDateTime")
check("auth required", d("GetDeviceInformation", auth=None), "NotAuthorized", status=401)
check("bad password", d("GetDeviceInformation", auth=(USER, "wrong")), "NotAuthorized", status=400)
opener = urllib.request.build_opener()
handler = urllib.request.HTTPDigestAuthHandler()
handler.add_password("MockCam", BASE, USER, PASS)
env = ('<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body>'
       '<tds:GetDeviceInformation xmlns:tds="http://www.onvif.org/ver10/device/wsdl"/></s:Body></s:Envelope>')
try:
    with urllib.request.build_opener(handler).open(urllib.request.Request(
            BASE + "/onvif/device_service", env.encode(), {"Content-Type": "application/soap+xml"}), timeout=10) as r:
        check("HTTP digest", (r.status, r.read().decode()), "MockCam")
except Exception as e:
    failed.append(f"HTTP digest: {e}")

# --- capabilities ------------------------------------------------------------
services = check("GetServices", d("GetServices", "<tds:IncludeCapability>true</tds:IncludeCapability>"),
                 "ver20/media/wsdl", "ver10/events/wsdl", "ver20/imaging/wsdl", "ver10/deviceIO/wsdl", "ver20/ptz/wsdl",
                 'MaxPullPoints="', 'MaximumNumberOfProfiles="', 'MoveStatus="true"', 'StatusPosition="true"')
check("GetCapabilities", d("GetCapabilities", "<tds:Category>All</tds:Category>"), "<tt:Events>", "<tt:Media>", "<tt:PTZ>",
      "<tt:Imaging>", "<tt:RTPMulticast>true</tt:RTPMulticast>")
check("Device GetServiceCapabilities", d("GetServiceCapabilities"), 'HttpDigest="true"', 'UsernameToken="true"')
for svc, call in [("events", ev), ("media2", m2), ("imaging", img), ("deviceio", dio), ("ptz", ptz), ("media", m)]:
    check(f"{svc} GetServiceCapabilities", call("GetServiceCapabilities"), "Capabilities")
check("GetWsdlUrl", d("GetWsdlUrl"), "WsdlUrl")
check("GetDeviceInformation", d("GetDeviceInformation"), "Manufacturer", "FirmwareVersion", "SerialNumber", "HardwareId")

# --- discovery settings ------------------------------------------------------
check("GetScopes", d("GetScopes"), "Profile/Streaming", "Profile/T")
loc = "onvif://www.onvif.org/location/lab"
check("SetScopes", d("SetScopes", f"<tds:Scopes>{loc}</tds:Scopes>"))
check("AddScopes", d("AddScopes", "<tds:ScopeItem>onvif://www.onvif.org/name/extra</tds:ScopeItem>"))
check("GetScopes after add", d("GetScopes"), loc, "name/extra")
check("RemoveScopes", d("RemoveScopes", "<tds:ScopeItem>onvif://www.onvif.org/name/extra</tds:ScopeItem>"), "name/extra")
check("fixed scope protected", d("RemoveScopes", "<tds:ScopeItem>onvif://www.onvif.org/Profile/T</tds:ScopeItem>"),
      "FixedScope", status=400)
check("GetDiscoveryMode", d("GetDiscoveryMode"), "Discoverable")
check("SetDiscoveryMode", d("SetDiscoveryMode", "<tds:DiscoveryMode>Discoverable</tds:DiscoveryMode>"))

# --- network -----------------------------------------------------------------
check("SetHostname", d("SetHostname", "<tds:Name>lab-cam</tds:Name>"))
check("GetHostname", d("GetHostname"), "lab-cam")
check("SetDNS", d("SetDNS", "<tds:FromDHCP>false</tds:FromDHCP><tds:DNSManual><tt:Type>IPv4</tt:Type><tt:IPv4Address>192.0.2.53</tt:IPv4Address></tds:DNSManual>"))
check("GetDNS", d("GetDNS"), "192.0.2.53")
check("SetNTP", d("SetNTP", "<tds:FromDHCP>false</tds:FromDHCP><tds:NTPManual><tt:Type>DNS</tt:Type><tt:DNSname>ntp.example.org</tt:DNSname></tds:NTPManual>"))
check("GetNTP", d("GetNTP"), "ntp.example.org")
check("GetNetworkInterfaces", d("GetNetworkInterfaces"), 'token="eth0"')
check("SetNetworkInterfaces", d("SetNetworkInterfaces", "<tds:InterfaceToken>eth0</tds:InterfaceToken><tds:NetworkInterface><tt:MTU>1400</tt:MTU></tds:NetworkInterface>"), "RebootNeeded")
check("GetNetworkProtocols", d("GetNetworkProtocols"), "HTTP", "RTSP")
check("SetNetworkProtocols", d("SetNetworkProtocols", "<tds:NetworkProtocols><tt:Name>RTSP</tt:Name><tt:Enabled>true</tt:Enabled><tt:Port>8554</tt:Port></tds:NetworkProtocols>"))
check("SetNetworkDefaultGateway", d("SetNetworkDefaultGateway", "<tds:IPv4Address>192.0.2.1</tds:IPv4Address>"))
check("GetNetworkDefaultGateway", d("GetNetworkDefaultGateway"), "192.0.2.1")

# --- system and users --------------------------------------------------------
now = datetime.datetime.now(datetime.timezone.utc)
check("SetSystemDateAndTime", d("SetSystemDateAndTime",
      "<tds:DateTimeType>Manual</tds:DateTimeType><tds:DaylightSavings>false</tds:DaylightSavings><tds:TimeZone><tt:TZ>JST-9</tt:TZ></tds:TimeZone>"
      f"<tds:UTCDateTime><tt:Time><tt:Hour>{now.hour}</tt:Hour><tt:Minute>{now.minute}</tt:Minute><tt:Second>{now.second}</tt:Second></tt:Time>"
      f"<tt:Date><tt:Year>{now.year}</tt:Year><tt:Month>{now.month}</tt:Month><tt:Day>{now.day}</tt:Day></tt:Date></tds:UTCDateTime>"))
check("GetSystemDateAndTime reflects settings", d("GetSystemDateAndTime"), "JST-9", "Manual")

user = "<tds:User><tt:Username>viewer</tt:Username><tt:Password>viewer-pass1</tt:Password><tt:UserLevel>User</tt:UserLevel></tds:User>"
check("CreateUsers", d("CreateUsers", user))
check("GetUsers", d("GetUsers"), "viewer", absent=("viewer-pass1",))
check("User level may read", d("GetDeviceInformation", auth=("viewer", "viewer-pass1")), "Manufacturer")
check("User level may not administer", d("GetUsers", auth=("viewer", "viewer-pass1")), "NotAuthorized", status=403)
check("SetUser", d("SetUser", user.replace(">User<", ">Operator<")))
check("DeleteUsers", d("DeleteUsers", "<tds:Username>viewer</tds:Username>"))
check("deleted user rejected", d("GetDeviceInformation", auth=("viewer", "viewer-pass1")), "NotAuthorized", status=400)

# --- DeviceIO / imaging ------------------------------------------------------
check("DeviceIO GetVideoSources", dio("GetVideoSources"), "VideoSource_1")
check("Media GetVideoSources", m("GetVideoSources"), "VideoSource_1")
src = "<timg:VideoSourceToken>VideoSource_1</timg:VideoSourceToken>"
check("GetImagingSettings", img("GetImagingSettings", src), "Brightness")
check("Imaging GetOptions", img("GetOptions", src), "Contrast")

# --- events ------------------------------------------------------------------
check("GetEventProperties", ev("GetEventProperties"), "MotionAlarm", "ImageTooDark", "ProfileChanged",
      "ConfigurationChanged", "messageContentFilter/ItemFilter", "ConcreteSet")


def pull_point(topic=None, content=None):
    inner = ""
    if topic or content:
        inner = "<tev:Filter>"
        if topic:
            inner += f'<wsnt:TopicExpression xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" Dialect="http://www.onvif.org/ver10/tev/topicExpression/ConcreteSet">{topic}</wsnt:TopicExpression>'
        if content:
            inner += f'<wsnt:MessageContent xmlns:wsnt="http://docs.oasis-open.org/wsn/b-2" Dialect="http://www.onvif.org/ver10/tev/messageContentFilter/ItemFilter">{content}</wsnt:MessageContent>'
        inner += "</tev:Filter>"
    text = check("CreatePullPointSubscription", ev("CreatePullPointSubscription", inner), "SubscriptionReference")
    return rebase(first(r"<wsa5:Address>([^<]+)</wsa5:Address>", text))


def pull(url, timeout="PT3S"):
    return soap("events", "PullMessages", f"<tev:Timeout>{timeout}</tev:Timeout><tev:MessageLimit>100</tev:MessageLimit>", url=url)


WSNT = ("wsnt", "http://docs.oasis-open.org/wsn/b-2")
all_events = pull_point()
media_only = pull_point("tns1:Media//.")
motion_true = pull_point("tns1:VideoSource/MotionAlarm", 'boolean(//tt:SimpleItem[@Name="State" and @Value="true"])')
check("initial properties", pull(all_events), "MotionAlarm", 'PropertyOperation="Initialized"')
check("SetSynchronizationPoint (events)", soap("events", "SetSynchronizationPoint", url=all_events))
check("properties resent", pull(all_events), "MotionAlarm")

check("SetImagingSettings", img("SetImagingSettings", src + "<timg:ImagingSettings><tt:Brightness>5</tt:Brightness></timg:ImagingSettings>"))
check("tamper event", pull(all_events), "ImageTooDark", 'Value="true"')
check("imaging persisted", img("GetImagingSettings", src), "<tt:Brightness>5</tt:Brightness>")
img("SetImagingSettings", src + "<timg:ImagingSettings><tt:Brightness>50</tt:Brightness></timg:ImagingSettings>")

req = urllib.request.Request(BASE + "/api/events/alarm", b'{"alarm":"motion","active":true}', {"Content-Type": "application/json"})
urllib.request.urlopen(req, timeout=10).read()
check("content filtered motion event", pull(motion_true), "MotionAlarm", 'Value="true"')
urllib.request.urlopen(urllib.request.Request(BASE + "/api/events/alarm", b'{"alarm":"motion","active":false}',
                       {"Content-Type": "application/json"}), timeout=10).read()

term = "<wsnt:TerminationTime>PT2M</wsnt:TerminationTime>"
check("Renew", soap("events", "Renew", term, url=media_only, ns=WSNT), "TerminationTime")

# push subscription (the container reaches the host through host.docker.internal)
received = []


class Sink(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        received.append(self.rfile.read(int(self.headers["Content-Length"])).decode())
        self.send_response(200)
        self.end_headers()

    def log_message(self, *a):
        pass


sink = http.server.ThreadingHTTPServer(("0.0.0.0", 0), Sink)
threading.Thread(target=sink.serve_forever, daemon=True).start()
consumer = f"http://host.docker.internal:{sink.server_address[1]}/notify"
text = check("Subscribe", soap("events", "Subscribe",
             f'<wsnt:ConsumerReference><wsa:Address xmlns:wsa="http://www.w3.org/2005/08/addressing">{consumer}</wsa:Address></wsnt:ConsumerReference>'
             "<wsnt:InitialTerminationTime>PT1M</wsnt:InitialTerminationTime>", ns=WSNT), "SubscriptionReference")
push_url = rebase(first(r"<wsa5:Address>([^<]+)</wsa5:Address>", text))

# --- Media2 ------------------------------------------------------------------
check("Media2 GetProfiles", m2("GetProfiles", "<tr2:Type>All</tr2:Type>"), 'token="Profile_1"', "<tr2:VideoEncoder",
      "<tr2:AudioEncoder", "<tr2:PTZ", "<tr2:VideoSource")
for kind in ["VideoSource", "VideoEncoder", "AudioSource", "AudioEncoder", "Metadata"]:
    check(f"Media2 Get{kind}Configurations", m2(f"Get{kind}Configurations"), "tr2:Configurations token=")
    check(f"Media2 Get{kind}ConfigurationOptions", m2(f"Get{kind}ConfigurationOptions"), "tr2:Options")
check("H264/H265/JPEG options", m2("GetVideoEncoderConfigurationOptions"), ">JPEG<", ">H264<", ">H265<")
check("GetVideoEncoderInstances", m2("GetVideoEncoderInstances", ct("tr2", "VSC_Profile_1")), "Total")

text = check("Media2 CreateProfile", m2("CreateProfile", "<tr2:Name>nvr</tr2:Name><tr2:Configuration><tr2:Type>VideoSource</tr2:Type><tr2:Token>VSC_Profile_1</tr2:Token></tr2:Configuration>"), "Token")
created = first(r"<tr2:Token>([^<]+)</tr2:Token>", text)
for kind, token in [("VideoEncoder", "VEC_Profile_1"), ("AudioSource", "ASC_Profile_1"), ("AudioEncoder", "AEC_Profile_1"),
                    ("Metadata", "MetadataConfig_1"), ("PTZ", "PTZConfig_1")]:
    check(f"AddConfiguration {kind}", m2("AddConfiguration", pt("tr2", created) +
          f"<tr2:Configuration><tr2:Type>{kind}</tr2:Type><tr2:Token>{token}</tr2:Token></tr2:Configuration>"))
check("created profile is complete", m2("GetProfiles", f"<tr2:Token>{created}</tr2:Token><tr2:Type>All</tr2:Type>"),
      "VEC_Profile_1", "ASC_Profile_1", "AEC_Profile_1", "MetadataConfig_1", "PTZConfig_1")
check("RemoveConfiguration", m2("RemoveConfiguration", pt("tr2", created) + "<tr2:Configuration><tr2:Type>PTZ</tr2:Type></tr2:Configuration>"))
check("ProfileChanged event", pull(media_only), "ProfileChanged", created)

check("Media2 GetStreamUri", m2("GetStreamUri", "<tr2:Protocol>RtspUnicast</tr2:Protocol>" + pt("tr2")), "rtsp://")
check("Media2 GetStreamUri over HTTP", m2("GetStreamUri", "<tr2:Protocol>RtspOverHttp</tr2:Protocol>" + pt("tr2")), "http://")
text = check("Media2 GetSnapshotUri", m2("GetSnapshotUri", pt("tr2")), "/api/snapshot/")
try:
    with urllib.request.urlopen(rebase(first(r"<tr2:Uri>([^<]+)</tr2:Uri>", text)), timeout=10) as r:
        check("snapshot is JPEG", (r.status, r.read()[:2].hex()), "ffd8")
except Exception as e:
    failed.append(f"snapshot: {e}")
check("Media2 SetSynchronizationPoint", m2("SetSynchronizationPoint", pt("tr2")))
check("StartMulticastStreaming", m2("StartMulticastStreaming", pt("tr2")))
check("StopMulticastStreaming", m2("StopMulticastStreaming", pt("tr2")))

enc = first(r'(<tr2:Configurations token="VEC_Profile_2".*?</tr2:Configurations>)', m2("GetVideoEncoderConfigurations")[1])
new = re.sub(r"<tt:FrameRateLimit>\d+<", "<tt:FrameRateLimit>10<", enc).replace("tr2:Configurations", "tr2:Configuration")
check("SetVideoEncoderConfiguration", m2("SetVideoEncoderConfiguration", new))
check("encoder change persisted", m2("GetVideoEncoderConfigurations", ct("tr2", "VEC_Profile_2")), "<tt:FrameRateLimit>10<")
check("ConfigurationChanged event", pull(media_only), "ConfigurationChanged", "VEC_Profile_2")
for kind, token in [("VideoSource", "VSC_Profile_1"), ("AudioSource", "ASC_Profile_1"), ("AudioEncoder", "AEC_Profile_1"), ("Metadata", "MetadataConfig_1")]:
    cur = first(rf'(<tr2:Configurations token="{token}".*?</tr2:Configurations>)', m2(f"Get{kind}Configurations")[1])
    check(f"Set{kind}Configuration", m2(f"Set{kind}Configuration", cur.replace("tr2:Configurations", "tr2:Configuration")))
check("DeleteProfile", m2("DeleteProfile", f"<tr2:Token>{created}</tr2:Token>"))
check("fixed profile protected", m2("DeleteProfile", "<tr2:Token>Profile_1</tr2:Token>"), "DeletionOfFixedProfile", status=400)

# OSD
osd = ('<tr2:OSD token="{t}"><tt:VideoSourceConfigurationToken>VSC_Profile_1</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type>'
       "<tt:Position><tt:Type>UpperLeft</tt:Type></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>{x}</tt:PlainText></tt:TextString></tr2:OSD>")
check("GetOSDOptions", m2("GetOSDOptions", ct("tr2", "VSC_Profile_1")), "OSDOptions")
text = check("CreateOSD", m2("CreateOSD", osd.format(t="", x="LAB:CAM '1' %{x}")), "OSDToken")
token = first(r"<tr2:OSDToken>([^<]+)<", text)
check("SetOSD", m2("SetOSD", osd.format(t=token, x="LAB CAM")))
check("GetOSDs", m2("GetOSDs"), "LAB CAM")

# --- Media (Profile S) -------------------------------------------------------
check("Media GetProfiles", m("GetProfiles"), "Profile_1", "VideoEncoderConfiguration", "PTZConfiguration")
check("Media GetProfile", m("GetProfile", pt("trt")), "Profile_1")
check("Media GetStreamUri", m("GetStreamUri", pt("trt")), "rtsp://")
for kind in ["VideoSource", "VideoEncoder", "AudioSource", "AudioEncoder", "Metadata"]:
    text = check(f"Media Get{kind}Configurations", m(f"Get{kind}Configurations"), "trt:Configurations token=")
    token = first(r'trt:Configurations token="([^"]+)"', text)
    check(f"Media Get{kind}Configuration", m(f"Get{kind}Configuration", ct("trt", token)), "trt:Configuration token=")
    check(f"Media GetCompatible{kind}Configurations", m(f"GetCompatible{kind}Configurations", pt("trt")), "trt:Configurations token=")
    check(f"Media Get{kind}ConfigurationOptions", m(f"Get{kind}ConfigurationOptions", pt("trt")), "Options")
check("JPEG declared", m("GetVideoEncoderConfigurationOptions"), "<tt:JPEG>", "<tt:H264>")
check("Media GetAudioSources", m("GetAudioSources"), "AudioSources")
check("GuaranteedNumberOfVideoEncoderInstances", m("GetGuaranteedNumberOfVideoEncoderInstances", ct("trt", "VSC_Profile_1")), "TotalNumber")
check("Media CreateProfile", m("CreateProfile", "<trt:Name>s</trt:Name><trt:Token>S_Profile</trt:Token>"), 'token="S_Profile"')
for kind, token in [("VideoSource", "VSC_Profile_1"), ("VideoEncoder", "VEC_Profile_1"), ("AudioSource", "ASC_Profile_1"),
                    ("AudioEncoder", "AEC_Profile_1"), ("PTZ", "PTZConfig_1"), ("Metadata", "MetadataConfig_1")]:
    check(f"Media Add{kind}Configuration", m(f"Add{kind}Configuration", pt("trt", "S_Profile") + ct("trt", token)))
    check(f"Media Remove{kind}Configuration", m(f"Remove{kind}Configuration", pt("trt", "S_Profile")))
check("Media DeleteProfile", m("DeleteProfile", pt("trt", "S_Profile")))
check("Media SetSynchronizationPoint", m("SetSynchronizationPoint", pt("trt")))
check("Media StartMulticastStreaming", m("StartMulticastStreaming", pt("trt")))
check("Media StopMulticastStreaming", m("StopMulticastStreaming", pt("trt")))
for kind in ["VideoSource", "VideoEncoder", "AudioSource", "AudioEncoder", "Metadata"]:
    text = m(f"Get{kind}Configurations")[1]
    cur = first(r'(<trt:Configurations token=".*?</trt:Configurations>)', text)
    check(f"Media Set{kind}Configuration", m(f"Set{kind}Configuration",
          cur.replace("trt:Configurations", "trt:Configuration") + "<trt:ForcePersistence>true</trt:ForcePersistence>"))

# --- PTZ ---------------------------------------------------------------------
check("GetNodes", ptz("GetNodes"), "PositionGenericSpace", "VelocityGenericSpace", "HomeSupported>true", "MaximumNumberOfPresets")
check("GetNode", ptz("GetNode", "<tptz:NodeToken>" + first(r'PTZNode token="([^"]+)"', ptz("GetNodes")[1]) + "</tptz:NodeToken>"), "PTZNode")
check("PTZ GetConfigurations", ptz("GetConfigurations"), "PTZConfig_1")
check("PTZ GetConfiguration", ptz("GetConfiguration", "<tptz:PTZConfigurationToken>PTZConfig_1</tptz:PTZConfigurationToken>"), "PTZConfig_1")
check("PTZ GetConfigurationOptions", ptz("GetConfigurationOptions", ct("tptz", "PTZConfig_1")), "PTZTimeout")
check("PTZ GetCompatibleConfigurations", ptz("GetCompatibleConfigurations", pt("tptz")), "PTZConfig_1")
cfg = first(r"(<tptz:PTZConfiguration token=.*?</tptz:PTZConfiguration>)", ptz("GetConfigurations")[1].replace("\n", " "))
check("PTZ SetConfiguration", ptz("SetConfiguration", cfg + "<tptz:ForcePersistence>true</tptz:ForcePersistence>"))
vec = '<tptz:{0}><tt:PanTilt x="{1}" y="0"/><tt:Zoom x="0"/></tptz:{0}>'
check("AbsoluteMove", ptz("AbsoluteMove", pt("tptz") + vec.format("Position", "0.5")))
check("GetStatus", ptz("GetStatus", pt("tptz")), 'x="0.5000"', "MoveStatus")
check("RelativeMove", ptz("RelativeMove", pt("tptz") + vec.format("Translation", "0.1")))
check("ContinuousMove", ptz("ContinuousMove", pt("tptz") + vec.format("Velocity", "0.5") + "<tptz:Timeout>PT1S</tptz:Timeout>"))
check("moving", ptz("GetStatus", pt("tptz")), "MOVING")
threading.Event().wait(1.6)
check("move timeout honoured", ptz("GetStatus", pt("tptz")), "IDLE", absent=("MOVING",))
check("Stop", ptz("Stop", pt("tptz")))
check("SetPreset", ptz("SetPreset", pt("tptz") + "<tptz:PresetName>door</tptz:PresetName>"), "door")
check("GetPresets", ptz("GetPresets", pt("tptz")), "door")
check("GotoPreset", ptz("GotoPreset", pt("tptz") + "<tptz:PresetToken>door</tptz:PresetToken>"))
check("RemovePreset", ptz("RemovePreset", pt("tptz") + "<tptz:PresetToken>door</tptz:PresetToken>"))
check("SetHomePosition", ptz("SetHomePosition", pt("tptz")))
check("GotoHomePosition", ptz("GotoHomePosition", pt("tptz")))

check("DeleteOSD", m2("DeleteOSD", f"<tr2:OSDToken>{first(r'token=.(OSD_[0-9]+)', m2('GetOSDs')[1])}</tr2:OSDToken>"))
threading.Event().wait(1)
if received and any("NotificationMessage" in r for r in received):
    mockcam.passed += 1
else:
    failed.append(f"push Notify: {len(received)} messages received")
check("Unsubscribe (push)", soap("events", "Unsubscribe", url=push_url, ns=WSNT))
check("Unsubscribe (pull)", soap("events", "Unsubscribe", url=all_events, ns=WSNT))
check("unsubscribed pull point is gone", pull(all_events), "ResourceUnknown", status=400)

# --- destructive operations last ---------------------------------------------
check("SystemReboot", d("SystemReboot"), "Message")
threading.Event().wait(3)
check("SetSystemFactoryDefault", d("SetSystemFactoryDefault", "<tds:FactoryDefault>Hard</tds:FactoryDefault>"))
check("settings restored", d("GetScopes"), "location/any", absent=("location/lab",))

sink.shutdown()
print(f"passed {mockcam.passed}, failed {len(failed)}")
for f in failed:
    print(" -", f)
sys.exit(1 if failed else 0)
