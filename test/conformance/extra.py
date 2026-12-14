"""Behavioural checks for the Media (ver10) operations conformance.py does not call."""
import re, sys

from mockcam import soap

ok, bad = 0, []

def call(service, action, inner=''):
    global ok
    status, text = soap(service, action, inner)
    if status == 200 and action + 'Response' in text:
        ok += 1
    else:
        fault = re.search(r'<(?:\w+:)?Text[^>]*>([^<]*)', text)
        bad.append((service, action, status, fault.group(1) if fault else text[-200:]))
    return text

def token(text):
    m = re.search(r'<(?:trt|tr2):Configurations? [^>]*token="([^"]+)"', text)
    return m.group(1) if m else ''

def element(text, tag):
    m = re.search(r'<(trt:%s)[ >].*?</\1>' % tag, text, re.S)
    return m.group(0) if m else ''

profile = 'Profile_1'
pt = f'<trt:ProfileToken>{profile}</trt:ProfileToken>'
made = call('media', 'CreateProfile', '<trt:Name>extra</trt:Name>')
mine = re.search(r'token="([^"]+)"', made).group(1)
mp = f'<trt:ProfileToken>{mine}</trt:ProfileToken>'
for kind in ('VideoSource', 'VideoEncoder', 'AudioSource', 'AudioEncoder', 'Metadata'):
    plural = call('media', f'Get{kind}Configurations')
    tok = token(plural)
    ct = f'<trt:ConfigurationToken>{tok}</trt:ConfigurationToken>'
    call('media', f'Get{kind}Configuration', ct)
    call('media', f'Get{kind}ConfigurationOptions', pt + ct)
    call('media', f'Add{kind}Configuration', mp + ct)
    call('media', f'GetCompatible{kind}Configurations', mp)
    one = soap('media', f'Get{kind}Configuration', ct)[1]
    config = element(one, 'Configuration').replace('trt:Configuration', 'trt:Configuration')
    call('media', f'Set{kind}Configuration', config + '<trt:ForcePersistence>true</trt:ForcePersistence>')
for kind in ('Metadata', 'AudioEncoder', 'AudioSource', 'VideoEncoder', 'VideoSource'):
    call('media', f'Remove{kind}Configuration', mp)
call('media', 'DeleteProfile', mp)
call('deviceio', 'GetAudioOutputs')
call('deviceio', 'GetDigitalInputs')
call('deviceio', 'GetRelayOutputs')
call('imaging', 'GetMoveOptions', '<timg:VideoSourceToken>VideoSource_1</timg:VideoSourceToken>')
print('passed', ok, 'failed', len(bad))
for b in bad:
    print(' ', b)
sys.exit(1 if bad else 0)
