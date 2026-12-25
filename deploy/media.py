"""Offline Telegram audio preparation, analysis, speech and video previews."""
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


# Analyse the actual waveform, even when speech recognition finds no words.
RATE = 16000
WINDOW = 800
NATIVE_SECONDS = 300
MAX_NATIVE = 10 << 20


def contour(audio, offset=0):
    """Short-time levels and fundamental frequency for a single voice."""
    import numpy as np
    if len(audio) < WINDOW:
        return np.empty((0, 3))
    # 50 ms frames, at most 6000 frames per five-minute chunk. Process
    # the FFT in batches to bound peak memory on the shared gateway.
    hop = max(320, len(audio)//6000)
    frames = np.lib.stride_tricks.sliding_window_view(audio, WINDOW)[::hop]
    result = []
    for start in range(0, len(frames), 128):
        f = frames[start:start+128]
        x = f - f.mean(axis=1, keepdims=True)
        power = np.cumsum(x*x, axis=1, dtype=np.float64)
        level = 10*np.log10(np.maximum(power[:, -1]/WINDOW, 1e-10))
        # Normalized autocorrelation, corrected for the length of overlap.
        fft = np.fft.rfft(x, 2048)
        ac = np.fft.irfft(fft.real**2 + fft.imag**2, 2048)[:, 1:272]
        denom = power[:, -2:-273:-1] + power[:, -1:] - power[:, :271]
        corr = 2*ac / np.maximum(denom, 1e-8)
        c = corr[:, 1:-1]
        peaks = (c > corr[:, :-2]) & (c >= corr[:, 2:])
        peaks[:, :14] = False  # lags 16..270, roughly 60..1000 Hz
        strength = np.where(peaks, c, 0)
        good = (strength >= np.maximum(.68, .94*strength.max(axis=1, keepdims=True)))
        j = good.argmax(axis=1) + 1
        i = np.arange(len(j))
        a, b, d = corr[i, j-1], corr[i, j], corr[i, j+1]
        shift = .5*(a-d) / np.minimum(a-2*b+d, -1e-8)
        pitch = np.where(good.any(axis=1) & (level > -60),
                         RATE / (j+1+shift.clip(-.5, .5)), 0)
        result.append(np.column_stack((offset+((i+start)*hop+WINDOW/2)/RATE, pitch, level)))
    return np.concatenate(result)


def chart(directory, points, duration):
    import numpy as np
    from PIL import Image, ImageDraw, ImageFont
    if not points:
        return
    track = np.concatenate(points)
    if not len(track):
        return
    t, f, level = track.T
    threshold = max(-60, level.max()-40)
    voiced = f[(f > 0) & (level >= threshold)]
    text = f'{duration:.2f}초 · 최대 구간 RMS {level.max():.1f} dBFS'
    if len(voiced) >= 4:
        lo, mid, hi = np.percentile(voiced, [10, 50, 90])
        text += f' · 추정 기본주파수 F0 10/50/90백분위 {lo:.0f}/{mid:.0f}/{hi:.0f} Hz'
    else:
        text += ' · 안정적인 기본주파수 미검출'
    (directory/'voice.txt').write_text(text, encoding='utf-8')
    # Keep detailed measurements local for optional time-specific coaching.
    f[level < threshold] = 0
    np.savetxt(directory/'voice.csv', track, fmt='%.3f,%.1f,%.1f',
               header='seconds,f0_Hz_zero_if_unknown,rms_dBFS', comments='')
    font = ImageFont.load_default(size=14)
    image = Image.new('RGB', (880, 342), '#fafbfe')
    draw = ImageDraw.Draw(image)
    for top, height, label, ticks, color, values in (
        (30, 154, 'Estimated pitch (Hz, log scale)', [60, 120, 240, 480, 960], '#1355ac', f),
        (223, 86, 'RMS level (dBFS)', [-60, -40, -20, 0], '#057866', level)):
        draw.text((59, top-24), label, font=font, fill=color)
        def y(v):
            ratio = np.log2(max(60, v)/60)/4 if top == 30 else (v+60)/60
            return top+height-round(height*min(1, max(0, ratio)))
        for tick in ticks:
            row = y(tick)
            draw.line((56, row, 840, row), fill='#d6deeb')
            draw.text((47, row), str(tick), anchor='rm', fill='#34475a', font=font)
        for step in range(9):
            x = 56+98*step
            draw.line((x, top, x, top+height), fill='#dde5ed')
            if top == 223:
                draw.text((x, 316), f'{duration*step/8:.2f}s', anchor='mt', font=font, fill='#34475a')
        for i in range(0, len(values), max(1, len(values)//20000)):
            if top == 30 and not values[i]:
                continue
            x, row = round(56+t[i]*784/duration), y(values[i])
            if top == 30:
                draw.ellipse((x-2, row-2, x+2, row+2), fill=color)
            else:
                draw.line((x, top+height, x, row), fill=color, width=2)
    image.save(directory/'voice.png')


def native(path):
    import wave
    # Use a provider-independent WAV input. Never send a truncated excerpt.
    clip = subprocess.run(decode(path, ['-vn', '-t', str(NATIVE_SECONDS+1), '-fs', str(MAX_NATIVE),
        '-ac', '1', '-ar', str(RATE), '-f', 's16le', 'pipe:1']),
        stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=90)
    if clip.returncode or not clip.stdout:
        return False
    if len(clip.stdout) > RATE*2*NATIVE_SECONDS:
        # Keep the entire long recording when it fits in one compressed
        # attachment. A capped file is never treated as a complete clip.
        target = path.parent/'sound.mp3'
        result = subprocess.run(decode(path, ['-vn', '-map_metadata', '-1', '-ac', '1',
            '-ar', '24000', '-c:a', 'libmp3lame', '-b:a', '64k', '-fs', str(MAX_NATIVE),
            str(target)]), stderr=subprocess.DEVNULL, timeout=120)
        if result.returncode or not 0 < target.stat().st_size < MAX_NATIVE:
            target.unlink(missing_ok=True)
            return False
        return True
    with wave.open(str(path.parent/'sound.wav'), 'wb') as output:
        output.setparams((1, 2, RATE, 0, 'NONE', 'not compressed'))
        output.writeframes(clip.stdout)
    import numpy as np
    audio = np.frombuffer(clip.stdout, dtype='<i2').astype('float32') / 32768
    chart(path.parent, [contour(audio)], len(audio)/RATE)
    return True


def listen(path, acoustic=True):
    import numpy as np
    from faster_whisper import WhisperModel
    model = None
    points, duration = [], 0.0
    output = path.parent/'speech.txt'
    with subprocess.Popen(decode(path, ['-vn', '-ac', '1', '-ar', '16000',
                           '-f', 's16le', 'pipe:1']), stdout=subprocess.PIPE,
                           stderr=subprocess.DEVNULL) as proc, output.open('x', encoding='utf-8') as f:
        try:
            while pcm := proc.stdout.read(16000 * 2 * 300):
                audio = np.frombuffer(pcm, dtype='<i2').astype('float32') / 32768
                if acoustic:
                    points.append(contour(audio, duration))
                    duration += len(audio)/RATE
                if model is None:
                    model = WhisperModel('small', device='cpu', compute_type='int8',
                                         cpu_threads=2, local_files_only=True)
                segments, _ = model.transcribe(audio, beam_size=1, vad_filter=True,
                    vad_parameters=dict(min_silence_duration_ms=450),
                    condition_on_previous_text=False)
                for seg in segments:
                    text = seg.text.strip()
                    if text:
                        f.write(text + '\n')
            if proc.wait():
                output.unlink(missing_ok=True)
                return
            if acoustic:
                chart(path.parent, points, duration)
        finally:
            if proc.poll() is None:
                proc.kill()


if __name__ == '__main__':
    os.umask(0o077)
    kind, source = sys.argv[1:]
    path = Path(source)
    if kind == 'video':
        preview(path)
    if kind == 'native':
        sys.exit(0 if native(path) else 1)
    if kind in ('video', 'voice', 'audio'):
        listen(path, kind != 'video')
