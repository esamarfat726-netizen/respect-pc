import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

const RADIUS = 104;
const CIRCUMFERENCE = 2 * Math.PI * RADIUS;
const TICK_MS = 80;

type Severity = 'high' | 'medium' | 'low' | 'clean';
type Phase = 'idle' | 'running' | 'done' | 'cancelled';

interface DemoFile {
  id: string;
  name: string;
  severity: Severity;
  score: number;
  start: number;
  end: number;
}

const SEVERITY_LABEL: Record<Severity, string> = {
  high: 'خطورة عالية (تجريبي)',
  medium: 'خطورة متوسطة (تجريبي)',
  low: 'خطورة منخفضة (تجريبي)',
  clean: 'لا ملاحظات (تجريبي)',
};
const SEVERITY_RANK: Record<Severity, number> = { high: 3, medium: 2, low: 1, clean: 0 };

// Fictional, deterministic timeline. Times in ms of demo clock.
const RAW: Array<[string, Severity, number, number, number]> = [
  ['demo_resource_alpha.lua', 'medium', 62, 0, 1100],
  ['sample_loader_beta.dll', 'high', 91, 700, 2000],
  ['fictional_config.cfg', 'clean', 4, 1500, 2300],
  ['mock_injector_gamma.exe', 'high', 91, 2000, 3300],
  ['placeholder_menu.lua', 'low', 27, 2800, 3700],
  ['example_overlay_delta.dll', 'medium', 55, 3300, 4500],
  ['dummy_readme.txt', 'clean', 2, 4000, 4700],
  ['test_stub_epsilon.asi', 'low', 33, 4300, 5400],
];
const FILES: DemoFile[] = RAW.map(([name, severity, score, start, end], i) => ({
  id: `f${i}`, name, severity, score, start, end,
}));
const TOTAL_MS = Math.max(...FILES.map((f) => f.end));
const SORTED = [...FILES]
  .map((f, i) => ({ f, i }))
  .sort((a, b) =>
    SEVERITY_RANK[b.f.severity] - SEVERITY_RANK[a.f.severity] ||
    b.f.score - a.f.score || a.i - b.i)
  .map((x) => x.f);

function fileProgress(f: DemoFile, t: number) {
  return Math.min(1, Math.max(0, (t - f.start) / (f.end - f.start)));
}

export function ScanStartScreen() {
  const [elapsed, setElapsed] = useState(0);
  const [phase, setPhase] = useState<Phase>('idle');
  const timerRef = useRef<number | null>(null);

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearInterval(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  useEffect(() => clearTimer, [clearTimer]);

  useEffect(() => {
    if (phase === 'running' && elapsed >= TOTAL_MS) {
      clearTimer();
      setPhase('done');
    }
  }, [phase, elapsed, clearTimer]);

  const reduced = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  const start = () => {
    clearTimer();
    if (reduced()) {
      setElapsed(TOTAL_MS);
      setPhase('done');
      return;
    }
    setElapsed(0);
    setPhase('running');
    timerRef.current = window.setInterval(() => {
      setElapsed((cur) => Math.min(TOTAL_MS, cur + TICK_MS));
    }, TICK_MS);
  };

  const cancel = () => {
    clearTimer();
    setPhase('cancelled');
  };

  const progress = useMemo(() => {
    const sum = FILES.reduce((s, f) => s + fileProgress(f, elapsed), 0);
    return Math.round((sum / FILES.length) * 100);
  }, [elapsed]);

  const running = phase === 'running';
  const done = phase === 'done';

  const statusOf = (f: DemoFile) => {
    const p = fileProgress(f, elapsed);
    if (p >= 1) return 'done';
    if (p > 0) return 'active';
    return 'waiting';
  };
  const STATUS_LABEL = { done: 'تم', active: 'جارٍ', waiting: 'بانتظار' } as const;

  const message = running
    ? `جاري عرض الجدول الزمني التجريبي... ${progress}%`
    : done
      ? 'اكتمل العرض التجريبي. النتائج أدناه مرتبة من الأعلى خطورة.'
      : phase === 'cancelled'
        ? 'تم إلغاء العرض التجريبي. لا توجد نتائج.'
        : 'جاهز لبدء المعاينة';

  return (
    <main className="terminal-preview scan-preview">
      <div className="terminal-shell">
        <header className="terminal-topbar scan-topbar">
          <div className="terminal-brand" dir="ltr">
            <span className="terminal-brand-mark" aria-hidden="true">P.</span>
            <span>PC Checker</span>
          </div>
          <h1 className="scan-welcome" dir="ltr" data-testid="text-scan-welcome">
            welcome to <strong>PC Checker</strong>
          </h1>
        </header>

        <section className="scan-stage" aria-labelledby="scan-title">
          <p className="scan-eyebrow" dir="ltr">PC CHECKER / 03</p>
          <h2 id="scan-title" className="scan-title">بدء الفحص</h2>
          <p className="scan-description">اضغط START لمعاينة عرض تصميمي بملفات وهمية.</p>

          <div className="scan-dial">
            <svg className="scan-ring" viewBox="0 0 240 240" role="progressbar" aria-label="تقدم معاينة الملفات" aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress}>
              <defs>
                <linearGradient id="scan-ring-gradient" x1="0" y1="0" x2="1" y2="1">
                  <stop offset="0%" stopColor="#8555c0" />
                  <stop offset="100%" stopColor="#d3a4fa" />
                </linearGradient>
              </defs>
              <circle className="scan-ring-track" cx="120" cy="120" r={RADIUS} />
              <circle
                className="scan-ring-progress"
                cx="120"
                cy="120"
                r={RADIUS}
                strokeDasharray={CIRCUMFERENCE}
                strokeDashoffset={CIRCUMFERENCE * (1 - progress / 100)}
              />
            </svg>
            <button
              className="scan-start-button"
              type="button"
              onClick={start}
              disabled={running}
              aria-label="START — معاينة عداد الفحص التجريبي"
              aria-describedby="scan-disclaimer"
              data-testid="button-start-scan-preview"
            >
              <span className="scan-start-label">START</span>
              <span className="scan-progress-value" data-testid="text-scan-progress">
                {String(progress).padStart(2, '0')}%
              </span>
            </button>
          </div>

          <div className="scan-actions">
            {running && (
              <button type="button" className="scan-action" onClick={cancel} data-testid="button-cancel-scan-preview">
                إلغاء
              </button>
            )}
            {(done || phase === 'cancelled') && (
              <button type="button" className="scan-action" onClick={start} data-testid="button-replay-scan-preview">
                إعادة العرض
              </button>
            )}
          </div>

          <p className="scan-status" role="status" dir="rtl" data-testid="status-scan-preview">
            {message}
          </p>
          <p id="scan-disclaimer" className="scan-disclaimer" dir="rtl">
            معاينة تصميم فقط · الملفات والنتائج وهمية بالكامل · لا يتم فحص جهازك ولا يعني أي حكم وجود برمجية خبيثة مؤكدة
          </p>

          {(running || phase === 'cancelled') && (
            <ul className="scan-files" dir="rtl" aria-label="ملفات تجريبية وهمية" data-testid="list-scan-files">
              {FILES.map((f) => {
                const st = statusOf(f);
                return (
                  <li key={f.id} className={`scan-file is-${st}`} data-testid={`row-scan-file-${f.id}`}>
                    <span className="scan-file-name" dir="ltr">{f.name}</span>
                    <span className="scan-file-status">{phase === 'cancelled' && st !== 'done' ? 'توقف' : STATUS_LABEL[st]}</span>
                    <span className="scan-file-bar" aria-hidden="true">
                      <i style={{ transform: `scaleX(${fileProgress(f, elapsed)})` }} />
                    </span>
                  </li>
                );
              })}
            </ul>
          )}

          {done && (
            <section className="scan-results" dir="rtl" aria-labelledby="scan-results-title" data-testid="section-scan-results">
              <h3 id="scan-results-title" className="scan-results-title">نتائج تجريبية وهمية</h3>
              <p className="scan-results-note">ملفات وأحكام خيالية لغرض العرض فقط، وليست فحصًا فعليًا للجهاز.</p>
              <ol className="scan-results-list">
                {SORTED.map((f, i) => (
                  <li
                    key={f.id}
                    className={`scan-result sev-${f.severity}`}
                    style={{ animationDelay: `${i * 90}ms` }}
                    data-testid={`result-scan-file-${f.id}`}
                  >
                    <span className="scan-file-name" dir="ltr">{f.name}</span>
                    <span className="scan-result-sev">{SEVERITY_LABEL[f.severity]}</span>
                    <span className="scan-result-score" dir="ltr">{f.score}/100</span>
                  </li>
                ))}
              </ol>
            </section>
          )}
        </section>
      </div>
    </main>
  );
}
