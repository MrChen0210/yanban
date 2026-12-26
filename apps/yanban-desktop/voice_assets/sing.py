"""大肥鱼唱歌推理：RVC v2 音色转换（离线）。

输入必须是已有演唱干声 WAV（最好先分离人声、去混响），输出大肥鱼音色
演唱；纯歌词不能唱，朗读不冒充唱歌。参数默认按 dafeiyu-voice-model
仓库 README 推荐：RMVPE 音高、index_rate 0.60、protect 0.45、
响度包络 0.50、女声原调 0 / 男声 +10~+12。

权重是用户点击可选包后从原仓库/官方源下载的，不随研伴安装包分发；
大肥鱼模型限学习与个人娱乐、禁止未授权商业牟利与冒充真人，发布翻唱
请标注 AI 生成。RVC 架构代码 adapted from Applio (MIT)，见 rvc/。
"""
import argparse
import os
import sys
import time

os.environ.setdefault("HF_HUB_OFFLINE", "1")
os.environ.setdefault("TRANSFORMERS_OFFLINE", "1")
os.environ.setdefault("TOKENIZERS_PARALLELISM", "false")

F0_MIN, F0_MAX = 50.0, 1100.0


def coarse_f0(f0):
    import numpy as np

    f0_mel_min = 1127 * np.log(1 + F0_MIN / 700)
    f0_mel_max = 1127 * np.log(1 + F0_MAX / 700)
    f0_mel = 1127 * np.log(1 + np.maximum(f0, 0) / 700)
    voiced = f0_mel > 0
    f0_mel[voiced] = (f0_mel[voiced] - f0_mel_min) * 254 / (f0_mel_max - f0_mel_min) + 1
    f0_mel = np.clip(f0_mel, 1, 255)
    f0_mel[~voiced] = 1
    return np.rint(f0_mel).astype(np.int64)


def change_rms(source, target, sr, rate):
    """响度包络混合：让输出响度部分贴合原唱（README 推荐 0.50）。"""
    import librosa
    import numpy as np
    import torch
    import torch.nn.functional as F

    if rate >= 1:
        return target
    frame = sr // 100
    rms1 = librosa.feature.rms(y=source, frame_length=frame * 2, hop_length=frame)[0]
    rms2 = librosa.feature.rms(y=target, frame_length=frame * 2, hop_length=frame)[0]
    rms1 = F.interpolate(torch.from_numpy(rms1).float().unsqueeze(0).unsqueeze(0),
                         size=target.shape[0], mode="linear").squeeze().numpy()
    rms2 = F.interpolate(torch.from_numpy(rms2).float().unsqueeze(0).unsqueeze(0),
                         size=target.shape[0], mode="linear").squeeze().numpy()
    rms2 = np.maximum(rms2, 1e-6)
    return target * np.power(rms1, 1 - rate) * np.power(rms2, rate - 1)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", required=True)
    ap.add_argument("--input", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--pitch", type=int, default=0)
    ap.add_argument("--index-rate", type=float, default=0.6)
    ap.add_argument("--protect", type=float, default=0.45)
    ap.add_argument("--rms-rate", type=float, default=0.5)
    a = ap.parse_args()
    root = os.path.abspath(a.root)
    sys.path.insert(0, root)

    import faiss
    import librosa
    import numpy as np
    import soundfile as sf
    import torch
    import torch.nn.functional as F
    from transformers import HubertModel

    from rvc.rmvpe import RMVPE0Predictor
    from rvc.synthesizers import Synthesizer

    device = "cuda" if torch.cuda.is_available() else "cpu"
    print("torch", torch.__version__, "device", device, flush=True)
    t0 = time.time()

    audio, sr = sf.read(a.input, always_2d=False)
    if audio.ndim > 1:
        audio = audio.mean(axis=1)
    audio = audio.astype(np.float32)
    if sr != 16000:
        audio16 = librosa.resample(audio, orig_sr=sr, target_sr=16000)
    else:
        audio16 = audio
    peak = np.max(np.abs(audio16)) if len(audio16) else 0
    if peak > 1.0:
        audio16 = audio16 / peak
    print("input sr=%d samples16k=%d duration=%.2fs"
          % (sr, len(audio16), len(audio16) / 16000), flush=True)
    if len(audio16) < 16000:
        raise SystemExit("演唱干声太短（至少 1 秒）")

    # RVC 权重
    ckpt_path = os.path.join(
        root, "singing", "my_dafeiyu_v8_pure_balanced_50e_2050s.pth")
    ckpt = torch.load(ckpt_path, map_location="cpu", weights_only=False)
    config = list(ckpt["config"])
    target_sr = int(config[-1])
    print("rvc version=%s sr=%d f0=%s embedder=%s"
          % (ckpt.get("version"), target_sr, ckpt.get("f0"),
             ckpt.get("embedder_model")), flush=True)
    net_g = Synthesizer(*config, use_f0=True)
    del net_g.enc_q  # 推理权重已剥离 posterior encoder
    missing, unexpected = net_g.load_state_dict(ckpt["weight"], strict=False)
    missing = [k for k in missing if not k.startswith("enc_q.")]
    if missing or unexpected:
        raise SystemExit("RVC 权重与架构不匹配 missing=%s unexpected=%s"
                         % (missing[:5], unexpected[:5]))
    net_g.eval().to(device)

    # ContentVec 特征 + FAISS 索引
    embedder = HubertModel.from_pretrained(
        os.path.join(root, "rvc-aux", "contentvec")).eval().to(device)
    index = faiss.read_index(os.path.join(
        root, "singing", "my_dafeiyu_v8_pure_balanced.index"))
    big_npy = index.reconstruct_n(0, index.ntotal)
    print("faiss index vectors=%d dim=%d" % (index.ntotal, big_npy.shape[1]),
          flush=True)

    rmvpe = RMVPE0Predictor(
        os.path.join(root, "rvc-aux", "predictors", "rmvpe.pt"), device=device)
    print("MODELS_LOADED elapsed=%.1fs" % (time.time() - t0), flush=True)

    def convert_chunk(chunk16):
        """chunk16: 16kHz float32 单声道 -> target_sr float32。"""
        with torch.no_grad():
            feats_in = torch.from_numpy(chunk16).float().view(1, -1).to(device)
            feats = embedder(feats_in)["last_hidden_state"]  # [1,T,768] 50fps
            feats0 = feats.clone()
            if a.index_rate > 0:
                query = feats[0].float().cpu().numpy()
                score, ix = index.search(query, k=8)
                weight = np.square(1.0 / np.maximum(score, 1e-9))
                weight = weight / weight.sum(axis=1, keepdims=True)
                retrieved = np.sum(big_npy[ix] * np.expand_dims(weight, axis=2), axis=1)
                feats = (torch.from_numpy(retrieved).float().unsqueeze(0).to(device)
                         * a.index_rate + feats * (1 - a.index_rate))
            feats = F.interpolate(feats.permute(0, 2, 1), scale_factor=2).permute(0, 2, 1)
            feats0 = F.interpolate(feats0.permute(0, 2, 1), scale_factor=2).permute(0, 2, 1)
            p_len = min(len(chunk16) // 160, feats.shape[1])

            f0 = rmvpe.infer_from_audio(chunk16, thred=0.03)
            f0 = np.asarray(f0, dtype=np.float32).reshape(-1)
            if len(f0) < p_len:
                f0 = np.pad(f0, (0, p_len - len(f0)))
            f0 = f0[:p_len] * (2.0 ** (a.pitch / 12.0))
            pitch = torch.from_numpy(coarse_f0(f0)).unsqueeze(0).to(device)
            pitchf = torch.from_numpy(f0).unsqueeze(0).to(device)

            feats = feats[:, :p_len]
            if a.protect < 0.5:
                pitchff = pitchf.clone()
                pitchff[pitchf > 0] = 1
                pitchff[pitchf < 1] = a.protect
                feats = feats * pitchff.unsqueeze(-1) + feats0[:, :p_len] * (
                    1 - pitchff.unsqueeze(-1))
            sid = torch.LongTensor([0]).to(device)
            p_len_t = torch.LongTensor([p_len]).to(device)
            out = net_g.infer(feats.float(), p_len_t, pitch, pitchf, sid)[0][0, 0]
            return out.data.cpu().float().numpy(), f0

    # 长音频分块（25 秒一块、0.4 秒重叠交叉淡化），避免显存/内存爆。
    chunk_len = 25 * 16000
    overlap = int(0.4 * 16000)
    pieces = []
    starts = list(range(0, len(audio16), chunk_len - overlap)) or [0]
    voiced_frames = total_frames = 0
    for i, start in enumerate(starts):
        chunk = audio16[start:start + chunk_len]
        if len(chunk) < 1600:
            break
        t1 = time.time()
        out, f0 = convert_chunk(chunk)
        voiced_frames += int(np.sum(f0 > 0))
        total_frames += len(f0)
        print("chunk %d/%d in=%.2fs out=%d elapsed=%.1fs"
              % (i + 1, len(starts), len(chunk) / 16000, len(out),
                 time.time() - t1), flush=True)
        pieces.append(out)
        if start + chunk_len >= len(audio16):
            break
    if not pieces:
        raise SystemExit("没有可转换的音频")
    if len(pieces) == 1:
        result = pieces[0]
    else:
        overlap_out = int(overlap * target_sr / 16000)
        result = pieces[0]
        for piece in pieces[1:]:
            fade = np.linspace(0, 1, overlap_out, dtype=np.float32)
            mixed = result[-overlap_out:] * (1 - fade) + piece[:overlap_out] * fade
            result = np.concatenate([result[:-overlap_out], mixed, piece[overlap_out:]])
    print("f0 voiced ratio=%.3f" % (voiced_frames / max(total_frames, 1)), flush=True)

    source_at_target = librosa.resample(audio16, orig_sr=16000, target_sr=target_sr)
    n = min(len(source_at_target), len(result))
    result = change_rms(source_at_target[:n], result[:n], target_sr, a.rms_rate)
    peak = np.max(np.abs(result)) if len(result) else 0
    if peak > 0.98:
        result = result / peak * 0.98
    os.makedirs(os.path.dirname(os.path.abspath(a.out)), exist_ok=True)
    sf.write(a.out, result.astype(np.float32), target_sr, subtype="PCM_16")
    print("INFER_DONE elapsed=%.1fs out=%s size=%d sr=%d duration=%.2fs"
          % (time.time() - t0, a.out, os.path.getsize(a.out), target_sr,
             len(result) / target_sr), flush=True)


if __name__ == "__main__":
    main()
