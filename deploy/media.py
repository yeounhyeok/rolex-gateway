"""Offline Telegram speech transcription and video preview. No network or shell."""
import os
import subprocess
import sys
from pathlib import Path

os.environ.update(HF_HUB_OFFLINE='1', HF_HUB_DISABLE_TELEMETRY='1',
                  OPENBLAS_NUM_THREADS='1', OMP_NUM_THREADS='2')
# Only self-contained formats. Reject playlists and external references.
FORMATS = ('ogg,opus,matroska,webm,mov,mp4,m4a,3gp,3g2,mj2,mp3,wav,flac,'
           'aac,aiff,amr,asf,avi,mpeg,mpegts,flv,gif,apng,webp_pipe,caf,ac3')


def decode(path, args):
    return ['/usr/bin/ffmpeg', '-nostdin', '-v', 'error', '-threads', '1',
            '-max_alloc', '134217728', '-protocol_whitelist', 'file',
            '-format_whitelist', FORMATS, '-i', str(path), *args]


def preview(path):
    target = path.parent/'preview.jpg'
    result = subprocess.run(decode(path, ['-an', '-vf',
        'scale=512:384:force_original_aspect_ratio=decrease,pad=512:384:(ow-iw)/2:(oh-ih)/2,setsar=1,thumbnail=30,tile=2x2',
        '-frames:v', '1', '-q:v', '4', '-threads', '1', str(target)]),
        stderr=subprocess.DEVNULL, timeout=60)
    if result.returncode or not target.is_file():
        target.unlink(missing_ok=True)


def listen(path):
    import numpy as np
    from faster_whisper import WhisperModel
    model = None
    output = path.parent/'speech.txt'
    with subprocess.Popen(decode(path, ['-vn', '-ac', '1', '-ar', '16000',
                           '-f', 's16le', 'pipe:1']), stdout=subprocess.PIPE,
                           stderr=subprocess.DEVNULL) as proc, output.open('x', encoding='utf-8') as f:
        try:
            while pcm := proc.stdout.read(16000 * 2 * 300):
                if model is None:
                    model = WhisperModel('small', device='cpu', compute_type='int8',
                                         cpu_threads=2, local_files_only=True)
                audio = np.frombuffer(pcm, dtype='<i2').astype('float32') / 32768
                segments, _ = model.transcribe(audio, beam_size=1, vad_filter=True,
                    vad_parameters=dict(min_silence_duration_ms=450),
                    condition_on_previous_text=False)
                for seg in segments:
                    text = seg.text.strip()
                    if text:
                        f.write(text + '\n')
            if proc.wait():
                output.unlink(missing_ok=True)
        finally:
            if proc.poll() is None:
                proc.kill()


if __name__ == '__main__':
    os.umask(0o077)
    kind, source = sys.argv[1:]
    path = Path(source)
    if kind == 'video':
        preview(path)
    if kind in ('video', 'voice', 'audio'):
        listen(path)
