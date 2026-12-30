"""Generate original, deterministic ebook fixtures using the standard library."""
import base64
from pathlib import Path
import struct
import sys
import zipfile

root = Path(sys.argv[1])
image = sys.stdin.buffer.read()
xhtml = 'http://www.w3.org/1999/xhtml'

def document(body, head=''):
    return f'<html xmlns="{xhtml}"><head><title>Reader test</title>{head}</head><body>{body}</body></html>'

with zipfile.ZipFile(root / 'book.epub', 'w') as z:
    z.writestr('mimetype', 'application/epub+zip')
    z.writestr('META-INF/container.xml', '<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="OEBPS/book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>')
    z.writestr('OEBPS/book.opf', '''<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
      <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Reader Test</dc:title><dc:identifier id="id">fixture</dc:identifier><dc:language>en</dc:language><meta property="dcterms:modified">2026-01-01T00:00:00Z</meta></metadata>
      <manifest>
        <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
        <item id="cover" href="cover.xhtml" media-type="application/xhtml+xml"/>
        <item id="picture" href="cover.png" media-type="image/png" properties="cover-image"/>
        <item id="style" href="book.css" media-type="text/css"/>
        <item id="chapter" href="chapter.xhtml" media-type="application/xhtml+xml"/>
        <item id="notes" href="notes.xhtml" media-type="application/xhtml+xml"/>
      </manifest>
      <spine><itemref idref="cover"/><itemref idref="chapter"/><itemref idref="notes"/></spine>
    </package>''')
    z.writestr('OEBPS/nav.xhtml', document('''<nav xmlns:epub="http://www.idpf.org/2007/ops" epub:type="toc"><ol>
      <li><a href="cover.xhtml">封面</a></li>
      <li><a href="chapter.xhtml">正文</a><ol><li><a href="chapter.xhtml#nested">小节</a></li></ol></li>
      <li><a href="notes.xhtml">注释</a></li></ol></nav>'''))
    z.writestr('OEBPS/cover.png', image)
    z.writestr('OEBPS/cover.xhtml', document('<img src="cover.png" alt="测试封面"/>'))
    z.writestr('OEBPS/book.css', '@import "/api/ebook-probe-import"; h1 { color: rgb(12, 90, 87); } body { background-image: url("/api/ebook-probe-css"); }')
    paragraphs = ''.join(f'<p>Line {i:03}. The reader should remember the position within this chapter.</p>' for i in range(180))
    z.writestr('OEBPS/chapter.xhtml', document('''
      <h1>Read me</h1><pre>fn main() { return; }</pre><table><tr><td>Table cell</td></tr></table>
      <img src="cover.png" alt="章节插图"/><img src="/api/ebook-probe-image" alt="外链图片"/>
      <img src="https://reader-probe.invalid/external.png" alt="外网图片"/>
      <iframe src="/api/ebook-probe-frame"></iframe>
      <script>parent.document.documentElement.dataset.ebookScript = "yes"</script>
      <h2 id="nested">Nested heading</h2><p>NeedleInBook appears in search results.</p>
      <a href="notes.xhtml#note">Read footnote</a>
      <a href="/api/ebook-probe-link">External link</a>
    ''' + paragraphs, '<link rel="stylesheet" href="book.css"/>'))
    z.writestr('OEBPS/notes.xhtml', document('<p id="note">This is the footnote.</p><a href="chapter.xhtml#nested">Back</a>'))

def uint(value):
    return struct.pack('>I', value)

def vwi(value):
    data = [128 | (value & 127)]
    while value > 127:
        value >>= 7
        data.append(value & 127)
    return bytes(reversed(data))

def index(tags, name, values):
    tagx = b'TAGX' + uint(12 + len(tags) * 4) + uint(1) + b''.join(bytes(tag) for tag in tags)
    header = bytearray(192)
    header[:4] = b'INDX'
    for offset, value in [(4, 192), (24, 1), (28, 65001)]:
        header[offset:offset+4] = uint(value)
    data = bytearray(header)
    row = bytes([len(name)]) + name + bytes([sum(tag[2] for tag in tags)]) + b''.join(vwi(i) for i in values)
    data[20:24] = uint(len(data) + len(row))
    return bytes(header) + tagx, bytes(data) + row + b'IDXT' + struct.pack('>H', len(data))

def mobi(version, protected=False):
    header = bytearray(16 + 264)
    header[0:2] = struct.pack('>H', 1)
    header[8:14] = struct.pack('>HHH', 1, 4096, 2 if protected else 0)
    header[16:20] = b'MOBI'
    for offset, value in [(20, 264), (24, 2), (28, 65001), (36, version), (108, 2),
                          (128, 0x40), (192, 0xffffffff), (244, 0xffffffff), (260, 0xffffffff)]:
        header[offset:offset+4] = uint(value)
    extra = [uint(201) + uint(12) + uint(0), uint(503) + uint(15) + b'Fixture']
    header.extend(b'EXTH' + uint(12 + sum(map(len, extra))) + uint(len(extra)) + b''.join(extra))
    if version == 6:
        records = [bytes(header), b'<html><body><h1>Legacy MOBI</h1><img recindex="00001"></body></html>', image]
    else:
        skeleton = document('').encode()
        frag = b'<h1>KF8 body</h1><img src="kindle:embed:0001?mime=image/png" alt="KF8 cover"/>'
        skel_index = index([(1, 1, 1, 0), (6, 2, 2, 0)], b'one', [1, 0, len(skeleton)])
        frag_index = index([(2, 1, 1, 0), (4, 1, 2, 0), (6, 2, 4, 0)], str(skeleton.index(b'</body>')).encode(), [0, 0, 0, len(frag)])
        header[248:256] = uint(5) + uint(3)
        records = [bytes(header), skeleton + frag, image, *skel_index, *frag_index]
    pdb = bytearray(78 + len(records) * 8 + 2)
    pdb[60:68] = b'BOOKMOBI'
    pdb[76:78] = struct.pack('>H', len(records))
    offset = len(pdb)
    for i, record in enumerate(records):
        pdb[78+i*8:86+i*8] = uint(offset) + uint(i + 1)
        offset += len(record)
    return bytes(pdb) + b''.join(records)

(root / 'legacy.mobi').write_bytes(mobi(6))
(root / 'modern.azw3').write_bytes(mobi(8))
(root / 'modern.kf8').write_bytes(mobi(8))
(root / 'protected.azw3').write_bytes(mobi(8, True))
(root / 'broken.epub').write_bytes(b'invalid')
(root / 'fiction.fb2').write_text(f'''<?xml version="1.0" encoding="UTF-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0" xmlns:l="http://www.w3.org/1999/xlink">
<description><title-info><genre>prose</genre><author><nickname>Files</nickname></author><book-title>FB2 Test</book-title>
<coverpage><image l:href="#cover"/></coverpage><lang>en</lang></title-info></description>
<body><section><title><p>FB2 body</p></title><p>Fixture paragraph</p></section></body>
<binary id="cover" content-type="image/png">{base64.b64encode(image).decode()}</binary>
</FictionBook>''')

with zipfile.ZipFile(root / 'fixed.epub', 'w') as z:
    z.writestr('mimetype', 'application/epub+zip')
    z.writestr('META-INF/container.xml', '<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container" version="1.0"><rootfiles><rootfile full-path="book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>')
    z.writestr('book.opf', '''<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
      <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Fixed Fixture</dc:title><dc:identifier id="id">fixed</dc:identifier><dc:language>en</dc:language>
        <meta property="rendition:layout">pre-paginated</meta><meta property="rendition:spread">none</meta></metadata>
      <manifest><item id="one" href="first.xhtml" media-type="application/xhtml+xml"/>
        <item id="two" href="second.svg" media-type="image/svg+xml"/></manifest>
      <spine><itemref idref="one"/><itemref idref="two"/></spine></package>''')
    z.writestr('first.xhtml', document('<p style="position:absolute;left:100px;top:100px">Fixed page one</p>',
      '<meta name="viewport" content="width=400,height=600"/>'))
    z.writestr('second.svg', '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 600"><text x="50" y="100">Fixed page two</text></svg>')
