#!/usr/bin/env python3
"""Generate Windows .syso (COFF) embedding an .ico as RT_ICON/RT_GROUP_ICON.
Usage: tools_make_syso.py yanban.ico resource_windows_amd64.syso
No external deps; format mirrors akavel/rsrc output."""
import struct, sys

ico = open(sys.argv[1], 'rb').read()
reserved, typ, count = struct.unpack_from('<HHH', ico, 0)
assert reserved == 0 and typ == 1 and count > 0
entries = []
for i in range(count):
    w, h, colors, res, planes, bits, size, off = struct.unpack_from('<BBBBHHII', ico, 6 + 16 * i)
    entries.append((w, h, colors, planes, bits, ico[off:off + size]))

# Layout .rsrc section:
# root dir(16) + 2 entries(16) | icon type dir(16)+count entries | group type dir(16)+1 entry
# | per-icon lang dirs (16+8 each) | group lang dir | data entries (16 each) | icon blobs | group blob
ICON, GROUP = 3, 14
root_off = 0
icon_dir_off = 16 + 16
group_dir_off = icon_dir_off + 16 + 8 * count
lang_off = group_dir_off + 16 + 8
group_lang_off = lang_off + count * 24
data_off = group_lang_off + 24
blob_off = data_off + (count + 1) * 16

blobs, blob_offsets, cur = [], [], blob_off
for e in entries:
    blob_offsets.append(cur); blobs.append(e[5]); cur += len(e[5])
group_blob = struct.pack('<HHH', 0, 1, count)
for i, (w, h, colors, planes, bits, data) in enumerate(entries):
    group_blob += struct.pack('<BBBBHHIH', w, h, colors, 0, planes, bits, len(data), i + 1)
group_blob_off = cur
section_size = cur + len(group_blob)

sec = bytearray(section_size)
def dir_hdr(off, n_named, n_id):
    struct.pack_into('<IIHHHH', sec, off, 0, 0, 0, 0, n_named, n_id)
def dir_entry(off, name, target, is_dir):
    struct.pack_into('<II', sec, off, name, target | (0x80000000 if is_dir else 0))

dir_hdr(root_off, 0, 2)
dir_entry(root_off + 16, ICON, icon_dir_off, True)
dir_entry(root_off + 24, GROUP, group_dir_off, True)
dir_hdr(icon_dir_off, 0, count)
for i in range(count):
    dir_entry(icon_dir_off + 16 + 8 * i, i + 1, lang_off + i * 24, True)
    dir_hdr(lang_off + i * 24, 0, 1)
    dir_entry(lang_off + i * 24 + 16, 0x0409, data_off + i * 16, False)
dir_hdr(group_dir_off, 0, 1)
dir_entry(group_dir_off + 16, 1, group_lang_off, True)
dir_hdr(group_lang_off, 0, 1)
dir_entry(group_lang_off + 16, 0x0409, data_off + count * 16, False)

relocs = []
for i, e in enumerate(entries):
    struct.pack_into('<IIII', sec, data_off + i * 16, blob_offsets[i], len(e[5]), 0, 0)
    relocs.append(data_off + i * 16)
    sec[blob_offsets[i]:blob_offsets[i] + len(e[5])] = e[5]
struct.pack_into('<IIII', sec, data_off + count * 16, group_blob_off, len(group_blob), 0, 0)
relocs.append(data_off + count * 16)
sec[group_blob_off:group_blob_off + len(group_blob)] = group_blob

# COFF: header(20) + section header(40) + section data + relocations(10 each) + symbol table(18) + string table(4)
hdr_size = 20 + 40
reloc_off = hdr_size + section_size
sym_off = reloc_off + len(relocs) * 10
out = bytearray()
out += struct.pack('<HHIIIHH', 0x8664, 1, 0, sym_off, 1, 0, 0)  # AMD64, 1 section, 1 symbol
name = b'.rsrc\x00\x00\x00'
out += struct.pack('<8sIIIIIIHHI', name, 0, 0, section_size, hdr_size, reloc_off, 0,
                   len(relocs), 0, 0x40000040)  # INITIALIZED_DATA | READ
out += sec
for r in relocs:
    out += struct.pack('<IIH', r, 0, 0x0003)  # IMAGE_REL_AMD64_ADDR32NB, symbol 0
out += struct.pack('<8sIhHBB', name, 0, 1, 0, 3, 0)  # section symbol, STATIC
out += struct.pack('<I', 4)  # empty string table
open(sys.argv[2], 'wb').write(out)
print(f'{sys.argv[2]}: {len(out)} bytes, {count} icon sizes')
