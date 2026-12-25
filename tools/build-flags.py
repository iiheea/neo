"""Regenerate the checked-in atlas and name index; Rain itself needs no dependencies.
Python: Babel==2.18.0 and Pillow; npm install --ignore-scripts --prefix evidence/flags-build
flag-icons@7.5.0 @resvg/resvg-js@2.6.2. Use the Unicode License V3 in unicode.txt.
"""
import json
import io
import struct
import re
import subprocess
import tempfile
from pathlib import Path
from babel import Locale
from PIL import Image, ImageChops, ImageDraw

ROOT = Path(__file__).resolve().parents[1]
BUILD = ROOT / 'evidence/flags-build'
FLAGS = BUILD / 'node_modules/flag-icons'
ASSETS = ROOT / 'assets'
raw = json.loads((FLAGS / 'country.json').read_text('utf8'))
assert json.loads((FLAGS / 'package.json').read_text('utf8'))['version'] == '7.5.0'
entries = {c['code']: c for c in raw if c['iso']}
assert len(entries) == 249
extras = dict(ac='sh-ac', ta='sh-ta', ea='es', ic='ic', dg='dg', cp='cp', xk='xk', eu='eu', un='un')
entries.update({code: next(c for c in raw if c['code'] == src) for code, src in extras.items()})
keys = sorted(entries)
languages = [Locale.parse(n).territories for n in ('zh_Hans', 'zh_Hant', 'en')]
titles = {'hk':'中国香港', 'mo':'中国澳门', 'tw':'中国台湾'}
atlas = Image.new('RGBA', (16*52, ((len(keys)+15)//16)*36))
mask = Image.new('L', (192,128))
ImageDraw.Draw(mask).rounded_rectangle((0,0,191,127),radius=24,fill=255)
mask = mask.resize((48,32),Image.Resampling.LANCZOS)
with tempfile.TemporaryDirectory(dir=BUILD) as tmp:
    subprocess.run(['node', '-e', """
    const fs=require('fs'), {Resvg}=require('@resvg/resvg-js');
    for (const [key, name] of Object.entries(JSON.parse(fs.readFileSync(0,'utf8')))) {
        const svg = fs.readFileSync('node_modules/flag-icons/'+name);
        const pix = new Resvg(svg, {fitTo:{mode:'width', value:192},font:{loadSystemFonts:false}});
        fs.writeFileSync(process.argv[1]+'/'+key+'.png', pix.render().asPng());
    }
    """, tmp], input=json.dumps({k:v['flag_4x3'] for k,v in entries.items()}),text=True,check=True,cwd=BUILD)
    for idx, k in enumerate(keys):
        with Image.open(Path(tmp)/f'{k}.png') as im:
            img = im.convert('RGBA').resize((48,32),Image.Resampling.LANCZOS)
        img.putalpha(ImageChops.multiply(img.getchannel('A'),mask))
        assert img.getbbox() and img.getchannel('A').getextrema()[1] == 255, k
        atlas.paste(img, (idx % 16 * 52 + 2, idx // 16 * 36 + 2))
atlas.save(ASSETS/'flags.png', optimize=True)
# Store independent tiles so a user with four regions doesn't have to decode
# the full review atlas. The header is a little-endian offset table plus EOF.
pack = bytearray(4 * (len(keys) + 1))
for i in range(len(keys)):
    x,y = i % 16 * 52 + 2, i // 16 * 36 + 2
    stream = io.BytesIO()
    atlas.crop((x,y,x+48,y+32)).save(stream, 'PNG', optimize=True)
    struct.pack_into('<I', pack, i*4, len(pack))
    pack.extend(stream.getvalue())
struct.pack_into('<I', pack, len(keys)*4, len(pack))
(ASSETS/'flags.bin').write_bytes(pack)
extra_names = {
    'hk':'香港|hong kong|hongkong', 'mo':'澳门|澳門|macau|macao', 'tw':'台湾|臺灣|台灣|台北|臺北|taipei',
    'cn':'中国大陆|中國大陸|北京|上海|广州|深圳|beijing|shanghai|guangzhou|shenzhen',
    'jp':'东京|東京|大阪|横滨|东京湾|osaka|tokyo|豐橋|名古屋|nagoya',
    'sg':'狮城|獅城|新加坡|新嘉坡', 'kr':'首尔|首爾|首爾市|seoul|korea|釜山|busan',
    'us':'美国|美國|洛杉矶|洛杉磯|旧金山|三藩市|圣何塞|西雅图|纽约|紐約|芝加哥|达拉斯|達拉斯|硅谷|凤凰城|迈阿密|波特兰|拉斯维加斯|美西|美东|美中|usa|america|united states of america|los angeles|new york|san jose|san francisco|seattle|dallas|chicago|miami|phoenix|las vegas|atlanta|lax|nyc|sfo',
    'gb':'英国|英國|英格兰|伦敦|倫敦|london|manchester|great britain|britain|england',
    'de':'法兰克福|法蘭克福|柏林|慕尼黑|munich|frankfurt|berlin',
    'nl':'阿姆斯特丹|amsterdam', 'fr':'巴黎|马赛|paris|marseille',
    'au':'悉尼|雪梨|澳洲|墨尔本|墨爾本|墨爾本市|sydney|melbourne|brisbane|perth',
    'ca':'多伦多|多倫多|温哥华|溫哥華|蒙特利尔|toronto|vancouver|montreal',
    'nz':'奥克兰|奧克蘭|auckland|纽西兰|紐西蘭', 'in':'孟买|孟買|新德里|mumbai|delhi|bangalore',
    'id':'印尼|雅加达|雅加達|jakarta', 'my':'马来西亚|马来|大马|吉隆坡|kuala lumpur',
    'ru':'俄国|莫斯科|圣彼得堡|moscow|st petersburg', 'tr':'土耳其|伊斯坦布尔|istanbul|turkey|turkiye',
    'vn':'胡志明市|河内|hanoi|vietnam', 'th':'曼谷|bangkok',
    'ae':'阿联酋|阿聯酋|迪拜|杜拜|dubai|uae', 'ph':'马尼拉|manila',
    'br':'圣保罗|聖保羅|sao paulo|são paulo', 'za':'约翰内斯堡|johannesburg',
    'ch':'苏黎世|zurich', 'se':'斯德哥尔摩|stockholm', 'pl':'华沙|warsaw',
    'fi':'赫尔辛基|helsinki', 'at':'维也纳|vienna', 'es':'马德里|madrid',
    'it':'米兰|milan|rome|罗马', 'mx':'墨西哥城|mexico city',
    'eu':'欧盟|european union', 'un':'联合国|united nations'
}
aliases = {}
for k in keys:
    names = [t[k.upper()] for t in languages] + [titles.get(k,'')] + extra_names.get(k,'').split('|')
    if k not in extras:
        names.append(entries[k]['name'])
    for name in names:
        label = ' '.join(re.findall(r"[^\W\d_]+", name.lower()))
        if not label or len(label) < 2:
            continue
        if label in aliases and aliases[label] != k:
            raise ValueError((name,k,aliases[label]))
        aliases[label] = k

def table(name, rows, kind):
    out = [f'pub(super) static {name}: &[(&str, {kind})] = &[']
    for key, value in rows:
        out.append('    (' + json.dumps(key,ensure_ascii=False) + ', ' + json.dumps(value,ensure_ascii=False) + '),')
    return '\n'.join(out+ ['];',''])

gen = '// Generated by tools/build-flags.py. See LICENSE-flags.txt.\n'
gen += table('REGIONS', [(k,titles.get(k, languages[0][k.upper()])) for k in keys], '&str')
gen += table('NAMES', sorted((a,keys.index(k)) for a,k in aliases.items()), 'usize')
gen += f'pub(super) const MAX_NAME: usize = {max(len(k.encode()) for k in aliases)};\n'
(ASSETS/'regions.rs').write_text(gen,encoding='utf8',newline='\n')
license_file = ROOT/'LICENSE-flags.txt'
unicode_license = (BUILD/'unicode.txt').read_text('utf8') if (BUILD/'unicode.txt').exists() else license_file.read_text('utf8').split('CLDR data:\n')[-1]
assert unicode_license.startswith("UNICODE LICENSE V3")
license_file.write_text("Flag artwork: flag-icons 7.5.0 (https://github.com/lipis/flag-icons)\n"+
                        (FLAGS/'LICENSE').read_text('utf8')+"\nCLDR data:\n"+unicode_license,encoding='utf8',newline='\n')
print(len(keys),len(aliases),atlas.size)
