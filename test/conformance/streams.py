"""Codec, metadata and continuity report. ffprobe/ffmpeg run inside the container.

It prints what it measured for a person to read; it does not pass or fail.
"""
import json, pathlib, re, subprocess, tempfile, time, urllib.request

from mockcam import BASE, CONTAINER, PASS, USER, first, soap


def api(method, path, body=None):
    req = urllib.request.Request(BASE + path, json.dumps(body).encode() if body else None,
                                 {"Content-Type": "application/json"}, method=method)
    with urllib.request.urlopen(req, timeout=20) as r:
        return json.loads(r.read() or "null")


def box(cmd, timeout=90):
    r = subprocess.run(["docker", "exec", CONTAINER, "sh", "-c", cmd], capture_output=True, timeout=timeout)
    return (r.stdout + r.stderr).decode("utf-8", "replace")


def url(token):
    return f"rtsp://{USER}:{PASS}@127.0.0.1:8554/live/{token}"


def probe(token, transport="tcp"):
    return box(f"timeout 30 ffprobe -v error -rtsp_transport {transport} -show_entries "
               f"stream=codec_name,width,height,sample_rate -of csv=p=0 '{url(token)}'").split()


profiles = api("GET", "/api/profiles")
p1 = profiles[0] if isinstance(profiles, list) else profiles["profiles"][0]
original = json.loads(json.dumps(p1))

for video, audio in [("MJPEG", "G711U"), ("H265", "G711A"), ("H264", "G726"), ("H264", "AAC")]:
    p1["video"]["codec"], p1["audio"]["codec"] = video, audio
    api("PUT", "/api/profiles/Profile_1", p1)
    time.sleep(4)
    for t in ["tcp", "udp"]:
        print(f"{video}+{audio} {t}:", probe("Profile_1", t))
    print("  decode:", box(f"timeout 30 ffmpeg -v error -rtsp_transport tcp -i '{url('Profile_1')}' -t 3 -f null - 2>&1 | head -5").strip() or "clean")
api("PUT", "/api/profiles/Profile_1", original)
time.sleep(4)

# metadata track
text = soap("media2", "CreateProfile", "<tr2:Name>meta</tr2:Name>"
            "<tr2:Configuration><tr2:Type>VideoSource</tr2:Type><tr2:Token>VSC_Profile_1</tr2:Token></tr2:Configuration>"
            "<tr2:Configuration><tr2:Type>VideoEncoder</tr2:Type><tr2:Token>VEC_Profile_1</tr2:Token></tr2:Configuration>"
            "<tr2:Configuration><tr2:Type>Metadata</tr2:Type></tr2:Configuration>")[1]
meta = first(r"<tr2:Token>([^<]+)<", text)
for t in ["tcp", "udp", "udp_multicast", "http"]:
    out = box(f"timeout 30 ffprobe -v error -rtsp_transport {t} -show_entries stream=codec_type -of csv=p=0 '{url(meta)}' 2>&1")
    print("metadata profile tracks", t, out.split())
out = box(f"timeout 8 ffmpeg -v error -rtsp_transport tcp -i '{url(meta)}' -map 0:d -c copy -f data pipe:1 2>&1 | head -c 1500")
print("metadata payload:", out[:700] or "(ffmpeg could not copy the data track)")
soap("media2", "DeleteProfile", f"<tr2:Token>{meta}</tr2:Token>")

# continuity across on-demand key frames: one reader, two sync points
script = (f"timeout 40 ffprobe -v error -rtsp_transport tcp -allowed_media_types video -read_intervals '%+14' "
          f"-show_entries packet=pts_time,flags -of csv=p=0 '{url('Profile_1')}' > /tmp/packets.txt 2>&1")
reader = subprocess.Popen(["docker", "exec", CONTAINER, "sh", "-c", script])
for _ in range(2):
    time.sleep(5)
    soap("media2", "SetSynchronizationPoint", "<tr2:ProfileToken>Profile_1</tr2:ProfileToken>")
reader.wait(timeout=60)
rows = [r.split(",") for r in box("cat /tmp/packets.txt").split() if re.match(r"^\d", r)]
pts = [float(r[0]) for r in rows]
gaps = [b - a for a, b in zip(pts, pts[1:])]
keys = [float(r[0]) for r in rows if "K" in r[1]]
print(f"continuity: packets={len(pts)} span={pts[-1] - pts[0]:.2f}s max_gap={max(gaps):.3f}s min_gap={min(gaps):.3f}s")
print("key frames at:", [round(k, 2) for k in keys])

# picture settings reach the encoder
def luma(token):
    out = box(f"timeout 30 ffmpeg -v error -rtsp_transport tcp -i '{url(token)}' -frames:v 1 -vf signalstats,metadata=print:file=- -f null - 2>&1")
    return first(r"YAVG=([0-9.]+)", out)


before = luma("Profile_1")
src = "<timg:VideoSourceToken>VideoSource_1</timg:VideoSourceToken>"
soap("imaging", "SetImagingSettings", src + "<timg:ImagingSettings><tt:Brightness>20</tt:Brightness></timg:ImagingSettings>")
time.sleep(7)
print("mean luma before/after brightness 20:", before, luma("Profile_1"))
soap("imaging", "SetImagingSettings", src + "<timg:ImagingSettings><tt:Brightness>50</tt:Brightness></timg:ImagingSettings>")
osd = soap("media2", "CreateOSD", '<tr2:OSD token=""><tt:VideoSourceConfigurationToken>VSC_Profile_1</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type>'
           "<tt:Position><tt:Type>LowerLeft</tt:Type></tt:Position><tt:TextString><tt:Type>Plain</tt:Type><tt:PlainText>PROFILE-T %{n} 'q' : x</tt:PlainText></tt:TextString></tr2:OSD>")[1]
time.sleep(7)
box(f"timeout 30 ffmpeg -v error -y -rtsp_transport tcp -i '{url('Profile_1')}' -frames:v 1 /tmp/osd.jpg")
osd_picture = str(pathlib.Path(tempfile.gettempdir()) / "mockcam-osd.jpg")
subprocess.run(["docker", "cp", f"{CONTAINER}:/tmp/osd.jpg", osd_picture], check=True)
soap("media2", "DeleteOSD", f"<tr2:OSDToken>{first(r'<tr2:OSDToken>([^<]+)<', osd)}</tr2:OSDToken>")

# explicit multicast streaming
soap("media2", "StartMulticastStreaming", "<tr2:ProfileToken>Profile_1</tr2:ProfileToken>")
cfg = soap("media2", "GetVideoEncoderConfigurations", "<tr2:ConfigurationToken>VEC_Profile_1</tr2:ConfigurationToken>")[1]
addr, port = first(r"<tt:IPv4Address>([^<]+)<", cfg), first(r"<tt:Port>(\d+)<", cfg)
listener = ("import socket,struct;s=socket.socket(2,2);s.setsockopt(1,2,1);s.bind(('',%s));"
            "s.setsockopt(0,35,struct.pack('4s4s',socket.inet_aton('%s'),socket.inet_aton('0.0.0.0')))" % (port, addr))
print("multicast destination:", addr, port)
print("multicast packets:", box(f"timeout 8 ffprobe -v error -protocol_whitelist udp,rtp,file -show_entries packet=size -of csv=p=0 -read_intervals '%+2' 'udp://{addr}:{port}?timeout=5000000' -f data 2>&1 | head -3").split() or
      box(f"timeout 6 nc -l -u -p {port} 2>/dev/null | head -c 100 | wc -c").strip())
soap("media2", "StopMulticastStreaming", "<tr2:ProfileToken>Profile_1</tr2:ProfileToken>")

print("picture with the OSD:", osd_picture)
