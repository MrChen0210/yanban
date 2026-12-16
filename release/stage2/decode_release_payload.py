import base64, hashlib, json, pathlib, zlib
stage = pathlib.Path(__file__).resolve().parent
out = stage / "out"; out.mkdir(exist_ok=True)
manifest = json.loads((stage / "assets.json").read_text(encoding="utf-8"))
for name, meta in manifest.items():
    parts = [ (stage / f"{name}.{i:03d}.b64").read_text(encoding="ascii") for i in range(meta["parts"]) ]
    raw = zlib.decompress(base64.b64decode("".join(parts)))
    assert len(raw) == meta["size"], (name, len(raw), meta["size"])
    assert hashlib.sha256(raw).hexdigest() == meta["sha256"], name
    target = out / {"setup":"yanban-1.1.0-setup.exe","desktop":"yanban-1.1.0-desktop.exe","apk":"yanban-1.1.0.apk"}[name]
    target.write_bytes(raw)
    print("decoded", target.name, len(raw))
