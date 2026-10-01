import { useEffect, useRef, useState } from 'react';
import { ArrowRight, RotateCcw, Volume2, VolumeX } from 'lucide-react';
import { previewLines } from './previewLines';
import { ScanStartScreen } from './ScanStartScreen';
import { DesktopScanScreen } from './DesktopScanScreen';
import { isDesktop } from './desktopBridge';

type Screen = 'entry' | 'loading' | 'start' | 'desktop';
const DESKTOP = isDesktop();
type Position = { line: number; column: number };

function currentScreen(): Screen {
  const screen = new URLSearchParams(DESKTOP ? window.location.hash.slice(1) : window.location.search).get('screen');
  return screen === 'loading' || screen === 'start' || screen === 'desktop' ? screen : 'entry';
}

function App() {
  const [screen, setScreen] = useState<Screen>(currentScreen);
  const [position, setPosition] = useState<Position>({ line: 0, column: 0 });
  const [run, setRun] = useState(0);
  const [playing, setPlaying] = useState(false);
  const [muted, setMuted] = useState(false);
  const audioRef = useRef<AudioContext | null>(null);
  const noiseBufferRef = useRef<AudioBuffer | null>(null);
  const activeSoundsRef = useRef<Set<AudioBufferSourceNode>>(new Set());
  // Opening a URL is never permission to play audio; only a click can enable it.
  const soundAllowedRef = useRef(false);
  const mutedRef = useRef(muted);
  mutedRef.current = muted;

  useEffect(() => {
    const onPopState = () => {
      soundAllowedRef.current = false;
      setPlaying(false);
      setPosition({ line: 0, column: 0 });
      setScreen(currentScreen());
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  useEffect(() => {
    return () => {
      soundAllowedRef.current = false;
      activeSoundsRef.current.forEach((sound) => {
        try { sound.stop(); } catch { /* Already stopped. */ }
      });
      activeSoundsRef.current.clear();
      if (audioRef.current) {
        void audioRef.current.close();
        audioRef.current = null;
      }
    };
  }, []);

  const stopActiveSounds = () => {
    activeSoundsRef.current.forEach((sound) => {
      try { sound.stop(); } catch { /* Already stopped. */ }
    });
    activeSoundsRef.current.clear();
  };

  const enableSoundFromGesture = () => {
    soundAllowedRef.current = true;
    try {
      if (!audioRef.current) audioRef.current = new window.AudioContext();
      if (audioRef.current.state === 'suspended') {
        void audioRef.current.resume().catch(() => {
          soundAllowedRef.current = false;
        });
      }
    } catch {
      // Audio is decorative. The preview still works if Web Audio is unavailable.
      soundAllowedRef.current = false;
    }
  };

  const clickSound = (index: number) => {
    const audio = audioRef.current;
    if (!soundAllowedRef.current || mutedRef.current || !audio || audio.state !== 'running') return;
    try {
      if (!noiseBufferRef.current) {
        const buffer = audio.createBuffer(1, Math.ceil(audio.sampleRate * 0.025), audio.sampleRate);
        const samples = buffer.getChannelData(0);
        for (let i = 0; i < samples.length; i += 1) {
          samples[i] = (Math.random() * 2 - 1) * (1 - i / samples.length);
        }
        noiseBufferRef.current = buffer;
      }
      const source = audio.createBufferSource();
      const filter = audio.createBiquadFilter();
      const envelope = audio.createGain();
      const now = audio.currentTime;
      source.buffer = noiseBufferRef.current;
      source.playbackRate.value = 0.9 + (index % 3) * 0.08;
      filter.type = 'bandpass';
      filter.frequency.value = 2700;
      filter.Q.value = 0.7;
      envelope.gain.setValueAtTime(0.035, now);
      envelope.gain.exponentialRampToValueAtTime(0.0001, now + 0.021);
      source.connect(filter);
      filter.connect(envelope);
      envelope.connect(audio.destination);
      activeSoundsRef.current.add(source);
      source.start(now);
      source.stop(now + 0.024);
      source.onended = () => {
        activeSoundsRef.current.delete(source);
        source.disconnect();
        filter.disconnect();
        envelope.disconnect();
      };
    } catch {
      // A suspended or unavailable output should never interrupt the animation.
    }
  };

  useEffect(() => {
    if (screen !== 'loading' || !playing || position.line >= previewLines.length) {
      stopActiveSounds();
      return;
    }

    const line = previewLines[position.line];
    const atLineEnd = position.column >= line.length;
    const delay = atLineEnd ? 40 : line[position.column] === ' ' ? 9 : 11 + ((position.column * 5) % 6);
    const timer = window.setTimeout(() => {
      if (atLineEnd) {
        if (position.line + 1 < previewLines.length) clickSound(position.line + 7);
        setPosition({ line: position.line + 1, column: 0 });
      } else {
        clickSound(position.column + position.line);
        setPosition({ line: position.line, column: position.column + 1 });
      }
    }, delay);
    return () => window.clearTimeout(timer);
    // The run token cancels and restarts any pending timeout on replay.
  }, [screen, playing, position, run]);

  const navigate = (next: Screen) => {
    if (DESKTOP) {
      // NavigateToString documents use about:blank: only fragment rewrites
      // are allowed, unlike normal web URLs with query-string routing.
      window.history.pushState({}, '', next === 'entry' ? '#entry' : `#screen=${next}`);
      setScreen(next);
      return;
    }
    const url = new URL(window.location.href);
    if (next === 'entry') url.searchParams.delete('screen');
    else url.searchParams.set('screen', next);
    window.history.pushState({}, '', url);
    setScreen(next);
  };

  useEffect(() => {
    if (screen !== 'loading' || !playing || position.line < previewLines.length) return;
    const timer = window.setTimeout(() => {
      navigate('start');
      setPlaying(false);
    }, 650);
    return () => window.clearTimeout(timer);
  }, [screen, playing, position.line, run]);

  const startPreview = () => {
    if (!muted) enableSoundFromGesture();
    setPosition({ line: 0, column: 0 });
    setRun((value) => value + 1);
    setPlaying(true);
    navigate('loading');
  };

  const replay = () => {
    stopActiveSounds();
    if (!muted) enableSoundFromGesture();
    setPosition({ line: 0, column: 0 });
    setRun((value) => value + 1);
    setPlaying(true);
  };

  const goBack = () => {
    soundAllowedRef.current = false;
    stopActiveSounds();
    setPlaying(false);
    navigate('entry');
  };

  const toggleMute = () => {
    if (!muted) stopActiveSounds();
    if (muted) enableSoundFromGesture();
    setMuted((value) => !value);
  };

  if (screen === 'entry') {
    return (
      <main className="checker-preview">
        <section className="checker-panel" aria-labelledby="checker-title">
          <h1 id="checker-title" className="checker-heading" dir="ltr" data-testid="text-product-name">
            PC Checker
          </h1>

          <div className="checker-fields" dir="rtl">
            <div className="checker-field">
              <label className="checker-label" htmlFor="checker-username">
                اسم المستخدم
              </label>
              <input
                className="checker-input"
                id="checker-username"
                name="username"
                type="text"
                autoComplete="off"
                spellCheck={false}
                data-testid="input-username"
              />
            </div>

            <div className="checker-field">
              <label className="checker-label" htmlFor="checker-password">
                كلمة المرور
              </label>
              <input
                className="checker-input"
                id="checker-password"
                name="password"
                type="password"
                autoComplete="off"
                data-testid="input-password"
              />
            </div>
          </div>
          <button id="button-preview-loading" className="checker-preview-action" type="button" onClick={startPreview} data-testid="button-preview-loading">
            {DESKTOP ? 'الدخول إلى الفحص المحلي' : 'معاينة شاشة التحميل'}
          </button>
          <p className="checker-preview-note" dir="rtl" data-testid="text-preview-disclaimer">
            {DESKTOP ? 'لا تتم قراءة بيانات الدخول أو إرسالها' : 'معاينة تصميم فقط · لا يتم استخدام بيانات الدخول'}
          </p>
        </section>
      </main>
    );
  }

  if (screen === 'desktop' || (screen === 'start' && DESKTOP)) {
    return <DesktopScanScreen />;
  }

  if (screen === 'start') {
    return <ScanStartScreen />;
  }

  const finished = position.line >= previewLines.length;
  const lastVisibleLine = Math.min(position.line, previewLines.length - 1);
  const visibleLineIndices = playing
    ? Array.from(
        { length: Math.min(lastVisibleLine + 1, 10) },
        (_, index) => Math.max(0, lastVisibleLine - 9) + index,
      )
    : [];
  return (
    <main className="terminal-preview">
      <div className="terminal-shell">
        <header className="terminal-topbar">
          <div className="terminal-brand" dir="ltr">
            <span className="terminal-brand-mark" aria-hidden="true">P.</span>
            <span>PC Checker</span>
          </div>
          <div className="terminal-top-actions">
            <button className="terminal-control" type="button" onClick={toggleMute} aria-label={muted ? 'تشغيل الصوت' : 'كتم الصوت'} aria-pressed={muted} data-testid="button-toggle-sound">
              {muted ? <VolumeX aria-hidden="true" /> : <Volume2 aria-hidden="true" />}
              <span dir="rtl">{muted ? 'تشغيل' : 'كتم'}</span>
            </button>
            <button className="terminal-control" type="button" onClick={replay} data-testid="button-replay-preview">
              <RotateCcw aria-hidden="true" />
              <span dir="rtl">إعادة</span>
            </button>
            <button className="terminal-control terminal-control-primary" type="button" onClick={goBack} data-testid="button-back-to-entry">
              <ArrowRight aria-hidden="true" />
              <span dir="rtl">رجوع</span>
            </button>
          </div>
        </header>

        <div className="terminal-stage">
          <section className="terminal-main" aria-label="تسلسل كتابة تجريبي">
            <div className="terminal-meta">
              <p className="terminal-kicker">VISUAL SEQUENCE / 02</p>
              <p className="terminal-disclosure" dir="rtl" data-testid="text-loading-disclosure">
                {DESKTOP ? 'أسطر البدء زخرفية فقط وليست فحصًا أو تسجيل دخول · الفحص الفعلي في الشاشة التالية' : 'معاينة بصرية فقط · لا فحص للجهاز ولا استخدام لبيانات الدخول'}
              </p>
            </div>
            <div className="terminal-window" data-testid="panel-loading-preview">
              <div className="terminal-window-head" dir="ltr">
                <span>PC_CHECKER / PREVIEW.SEQUENCE</span>
                <span>{playing ? finished ? 'DONE · 20/20' : `${String(position.line + 1).padStart(2, '0')}/20` : 'READY'}</span>
              </div>
              <div className="terminal-code" dir="ltr" aria-hidden="true">
                {visibleLineIndices.map((index) => {
                  const line = previewLines[index];
                  const visible = index < position.line ? line : line.slice(0, position.column);
                  return (
                    <div className="terminal-line" key={index}>
                      <span className="terminal-number">{String(index + 1).padStart(2, '0')}</span>
                      <span className="terminal-line-content">
                        {visible}
                        {!finished && index === position.line && <span className="terminal-cursor" />}
                      </span>
                    </div>
                  );
                })}
              </div>
              {!playing && (
                <button className="terminal-start" type="button" onClick={replay} data-testid="button-start-typing">
                  {muted ? 'ابدأ كتابة 20 سطر' : 'ابدأ كتابة 20 سطر بالصوت'}
                </button>
              )}
            </div>
            <p className="sr-only" role="status" data-testid="status-preview-sequence">
              {finished ? 'اكتملت كتابة العشرين سطرًا.' : playing ? 'تُكتب عشرون سطرًا شكليًا بالتتابع حرفًا حرفًا دون تنفيذ أوامر.' : 'اضغط لبدء كتابة عشرين سطرًا شكليًا بالصوت.'}
            </p>
          </section>
        </div>
      </div>
    </main>
  );
}

export default App;