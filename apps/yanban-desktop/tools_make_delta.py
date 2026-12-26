#!/usr/bin/env python3
"""Make YBD1 delta (same format as wails_update_delta.go) old->new."""
import hashlib, struct, sys
old=open(sys.argv[1],'rb').read(); new=open(sys.argv[2],'rb').read()
B=4096
blocks={}
for i in range(0,len(old)-B+1,B):
    blocks.setdefault(hashlib.sha256(old[i:i+B]).digest(),i)
out=bytearray(b'YBD1'); i=0
def match(at,size):
    if size!=B: return 0,False
    off=blocks.get(hashlib.sha256(new[at:at+size]).digest())
    return (off,True) if off is not None and old[off:off+size]==new[at:at+size] else (0,False)
while i<len(new):
    n=min(B,len(new)-i); where,copy=match(i,n); size=n; j=i+n
    while j<len(new):
        m=min(B,len(new)-j); o,c=match(j,m)
        if c!=copy or (c and o!=where+size): break
        size+=m; j+=m
    if copy:
        out+=b'\x01'+struct.pack('>QI',where,size)
    else:
        out+=b'\x02'+struct.pack('>I',size)+new[i:i+size]
    i+=size
out+=b'\x00'
open(sys.argv[3],'wb').write(out)
print(f"old={len(old)} new={len(new)} delta={len(out)} ratio={len(out)/len(new):.1%}")
