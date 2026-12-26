"""大肥鱼说话推理：IndexTTS-2 参考音频克隆（离线）。

由研伴可选包下载时写入模型根目录。权重与 IndexTTS 源码是用户点击后
从官方源下载的，不随研伴安装包分发；IndexTTS-2 受 bilibili Model Use
License 约束，大肥鱼母带限学习与个人娱乐。

CPU 路径已在服务器真生成验收（RTF 约 220，一句话十几分钟）；有 NVIDIA
显卡时自动走 CUDA + FP16。情绪母带存在时 alpha=0.6（仓库 README 推荐
0.65 附近，服务器验收用的 0.6）。
"""
import argparse
import os
import sys
import time

os.environ.setdefault("HF_HUB_OFFLINE", "1")
os.environ.setdefault("TRANSFORMERS_OFFLINE", "1")
os.environ.setdefault("TOKENIZERS_PARALLELISM", "false")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--root", required=True)
    ap.add_argument("--text", required=True)
    ap.add_argument("--out", required=True)
    ap.add_argument("--threads", type=int, default=0)
    a = ap.parse_args()
    root = os.path.abspath(a.root)
    sys.path.insert(0, os.path.join(root, "index-tts"))
    import torch

    if a.threads > 0:
        torch.set_num_threads(a.threads)
    device = "cuda" if torch.cuda.is_available() else "cpu"
    print("torch", torch.__version__, "device", device,
          "threads", torch.get_num_threads(), flush=True)
    from indextts.infer_v2 import IndexTTS2

    ckpt = os.path.join(root, "checkpoints")
    aux = {
        "w2v_bert": os.path.join(ckpt, "hf_cache", "w2v-bert-2.0"),
        "semantic_codec": os.path.join(ckpt, "hf_cache", "semantic_codec_model.safetensors"),
        "campplus": os.path.join(ckpt, "hf_cache", "campplus_cn_common.bin"),
        "bigvgan": os.path.join(ckpt, "hf_cache", "bigvgan"),
    }
    t0 = time.time()
    tts = IndexTTS2(
        cfg_path=os.path.join(ckpt, "config.yaml"),
        model_dir=ckpt,
        device=device,
        use_fp16=(device == "cuda"),
        use_cuda_kernel=False,
        use_deepspeed=False,
        use_accel=False,
        use_torch_compile=False,
        use_qwen_emo=False,
        aux_paths=aux,
    )
    print("MODEL_LOADED elapsed=%.1fs" % (time.time() - t0), flush=True)
    os.makedirs(os.path.dirname(os.path.abspath(a.out)), exist_ok=True)
    ref = os.path.join(root, "reference", "dafeiyu_ref_merged.wav")
    emo = os.path.join(root, "reference", "dafeiyu_emo_lively.wav")
    t1 = time.time()
    tts.infer(
        spk_audio_prompt=ref,
        text=a.text,
        output_path=a.out,
        emo_audio_prompt=emo if os.path.exists(emo) else None,
        emo_alpha=0.6,
        verbose=True,
    )
    print("INFER_DONE elapsed=%.1fs out=%s size=%d"
          % (time.time() - t1, a.out, os.path.getsize(a.out)), flush=True)


if __name__ == "__main__":
    main()
