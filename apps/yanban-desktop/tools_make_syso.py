#!/usr/bin/env python3
"""Generate Windows .syso embedding .ico (RT_ICON/RT_GROUP_ICON) + VS_VERSIONINFO.
Usage: tools_make_syso.py yanban.ico out.syso [version] [description]
Version info (CompanyName/FileVersion/ProductName...) reduces AV/SmartScreen
suspicion vs anonymous unsigned binaries. No external deps."""
import struct, sys

ico = open(sys.argv[1], 'rb').read()
version = sys.argv[3] if len(sys.argv) > 3 else "1.3.21"
desc = sys.argv[4] if len(sys.argv) > 4 else "研伴 Yanban"
reserved, typ, count = struct.unpack_from('<HHH', ico, 0)
assert reserved == 0 and typ == 1 and count > 0
entries = []
for i in range(count):
    w, h, colors, res, planes, bits, size, off = struct.unpack_from('<BBBBHHII', ico, 6 + 16 * i)
    entries.append((w, h, colors, planes, bits, ico[off:off + size]))

def pad4(b):
    return b + b'\x00' * ((-len(b)) % 4)
def wstring(s):
    return s.encode('utf-16le') + b'\x00\x00'
def _pad_len(n):
    return (-n) % 4
def node(key, value, vtype, children=(), offset=0):
    # VS_VERSIONINFO tree: every structure/value/child starts on a DWORD
    # boundary counted from the start of the version resource. The old
    # version padded relative to each node body only, which misaligned
    # children and made FileVersionInfo return empty publisher fields.
    kb = wstring(key)
    head = 6 + len(kb)
    pad1 = _pad_len(offset + head)
    vlen = len(value) // 2 if vtype == 1 else len(value)
    body = kb + b'\x00' * pad1 + value
    cur = offset + 6 + len(body)
    child_bytes = b''
    for child in children:
        pad = _pad_len(cur)
        child_bytes += b'\x00' * pad
        cur += pad
        cb = node(child[0], child[1], child[2], child[3] if len(child) > 3 else (), cur)
        child_bytes += cb
        cur += len(cb)
    body += child_bytes
    return struct.pack('<HHH', 6 + len(body), vlen, vtype) + body
vp = [int(x) for x in (version.split('.') + ['0','0','0'])[:4]]
fixed = struct.pack('<13I', 0xFEEF04BD, 0x00010000,
    (vp[0] << 16) | vp[1], (vp[2] << 16) | vp[3],
    (vp[0] << 16) | vp[1], (vp[2] << 16) | vp[3],
    0x3F, 0, 0x40004, 1, 0, 0, 0)
string_entries = [
    ('CompanyName', wstring('研伴 Yanban'), 1),
    ('FileDescription', wstring(desc), 1),
    ('FileVersion', wstring(version), 1),
    ('InternalName', wstring('yanban'), 1),
    ('LegalCopyright', wstring('Copyright 2026 Chen Yang'), 1),
    ('OriginalFilename', wstring('yanban-desktop.exe'), 1),
    ('ProductName', wstring('研伴 Yanban'), 1),
    ('ProductVersion', wstring(version), 1),
]
version_blob = node('VS_VERSION_INFO', fixed, 0, [
    ('StringFileInfo', b'', 1, [
        ('080404b0', b'', 1, string_entries),
    ]),
    ('VarFileInfo', b'', 1, [
        ('Translation', struct.pack('<HH', 0x0804, 1200), 0),
    ]),
])

ICON, GROUP, VERSION_RT = 3, 14, 16
# root: 3 type entries (icon, group, version)
icon_dir_off = 16 + 3 * 8
group_dir_off = icon_dir_off + 16 + 8 * count
ver_dir_off = group_dir_off + 16 + 8
lang_off = ver_dir_off + 16 + 8
group_lang_off = lang_off + count * 24
ver_lang_off = group_lang_off + 24
data_off = ver_lang_off + 24
blob_off = data_off + (count + 2) * 16
blobs, blob_offsets, cur = [], [], blob_off
for e in entries:
    blob_offsets.append(cur); blobs.append(e[5]); cur += len(e[5])
group_blob = struct.pack('<HHH', 0, 1, count)
for i, (w, h, colors, planes, bits, data) in enumerate(entries):
    group_blob += struct.pack('<BBBBHHIH', w, h, colors, 0, planes, bits, len(data), i + 1)
group_blob_off = cur; cur += len(group_blob)
ver_blob_off = cur; cur += len(version_blob)
section_size = cur
sec = bytearray(section_size)
def dir_hdr(off, n_id):
    struct.pack_into('<IIHHHH', sec, off, 0, 0, 0, 0, 0, n_id)
def dir_entry(off, name, target, is_dir):
    struct.pack_into('<II', sec, off, name, target | (0x80000000 if is_dir else 0))
dir_hdr(0, 3)
dir_entry(16, ICON, icon_dir_off, True)
dir_entry(24, GROUP, group_dir_off, True)
dir_entry(32, VERSION_RT, ver_dir_off, True)
dir_hdr(icon_dir_off, count)
for i in range(count):
    dir_entry(icon_dir_off + 16 + 8 * i, i + 1, lang_off + i * 24, True)
    dir_hdr(lang_off + i * 24, 1)
    dir_entry(lang_off + i * 24 + 16, 0x0804, data_off + i * 16, False)
dir_hdr(group_dir_off, 1)
dir_entry(group_dir_off + 16, 1, group_lang_off, True)
dir_hdr(group_lang_off, 1)
dir_entry(group_lang_off + 16, 0x0804, data_off + count * 16, False)
dir_hdr(ver_dir_off, 1)
dir_entry(ver_dir_off + 16, 1, ver_lang_off, True)
dir_hdr(ver_lang_off, 1)
dir_entry(ver_lang_off + 16, 0x0804, data_off + (count + 1) * 16, False)
relocs = []
for i, e in enumerate(entries):
    struct.pack_into('<IIII', sec, data_off + i * 16, blob_offsets[i], len(e[5]), 0, 0)
    relocs.append(data_off + i * 16)
struct.pack_into('<IIII', sec, data_off + count * 16, group_blob_off, len(group_blob), 0, 0)
relocs.append(data_off + count * 16)
struct.pack_into('<IIII', sec, data_off + (count + 1) * 16, ver_blob_off, len(version_blob), 0, 0)
relocs.append(data_off + (count + 1) * 16)
for off, blob in zip(blob_offsets, blobs):
    sec[off:off + len(blob)] = blob
sec[group_blob_off:group_blob_off + len(group_blob)] = group_blob
sec[ver_blob_off:ver_blob_off + len(version_blob)] = version_blob
hdr_size = 20 + 40
reloc_off = hdr_size + section_size
sym_off = reloc_off + len(relocs) * 10
out = bytearray()
out += struct.pack('<HHIIIHH', 0x8664, 1, 0, sym_off, 1, 0, 0)
name = b'.rsrc\x00\x00\x00'
out += struct.pack('<8sIIIIIIHHI', name, 0, 0, section_size, hdr_size, reloc_off, 0,
                   len(relocs), 0, 0x40000040)
out += sec
for r in relocs:
    out += struct.pack('<IIH', r, 0, 0x0003)
out += struct.pack('<8sIhHBB', name, 0, 1, 0, 3, 0)
out += struct.pack('<I', 4)
open(sys.argv[2], 'wb').write(out)
print(f'{sys.argv[2]}: {len(out)} bytes, {count} icon sizes, version {version}')
