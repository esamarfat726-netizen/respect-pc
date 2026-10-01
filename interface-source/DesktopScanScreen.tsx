import { useEffect, useMemo, useRef, useState } from 'react';
import { desktopBridge, type LocalScanState } from './desktopBridge';

const RADIUS = 104;
const CIRCUMFERENCE = 2 * Math.PI * RADIUS;
const PAGE = 50;

type Bridge = ReturnType<typeof desktopBridge>;
const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

export function DesktopScanScreen() {
  const [bridge, bridgeError] = useMemo<[Bridge | null, string]>(() => {
    try { return [desktopBridge(), '']; } catch (e) { return [null, errText(e)]; }
  }, []);
  const [folder, setFolder] = useState('');
  const [configured, setConfigured] = useState(false);
  const [configError, setConfigError] = useState('');
  const [consent, setConsent] = useState(false);
  const [starting, setStarting] = useState(false);
  const [state, setState] = useState<LocalScanState | null>(null);
  const [runError, setRunError] = useState('');
  const [cancelling, setCancelling] = useState(false);
  const [saving, setSaving] = useState(false);
  const [savedPath, setSavedPath] = useState('');
  const [saveError, setSaveError] = useState('');
  const [shown, setShown] = useState(PAGE);
  const [procShown, setProcShown] = useState(PAGE);

  const genRef = useRef(0);
  const timerRef = useRef<number | null>(null);
  const runIdRef = useRef<number | null>(null);
  const runningRef = useRef(false);
  const bridgeRef = useRef(bridge);

  const phase = state?.phase;
  const running = starting || phase === 'running';
  runningRef.current = phase === 'running';

  useEffect(() => {
    if (!bridge) return;
    let live = true;
    bridge.getConfig().then(
      (c) => { if (live) { setFolder(c.defaultFolder ?? ''); setConfigured(true); } },
      (e) => { if (live) setConfigError(errText(e)); },
    );
    return () => { live = false; };
  }, [bridge]);

  useEffect(() => () => {
    genRef.current += 1;
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    if (runningRef.current && runIdRef.current !== null && bridgeRef.current) {
      void bridgeRef.current.cancelScan(runIdRef.current).catch(() => undefined);
    }
  }, []);

  const poll = (b: Bridge, runId: number, gen: number) => {
    const tick = async () => {
      timerRef.current = null;
      if (gen !== genRef.current) return;
      try {
        const s = await b.getScanState(runId);
        if (gen !== genRef.current) return;
        if (s.runId !== runId) throw new Error('وصلت حالة لا تطابق الفحص الجاري.');
        setRunError('');
        setState(s);
        if (s.phase === 'running') timerRef.current = window.setTimeout(tick, 200);
      } catch (e) {
        if (gen !== genRef.current) return;
        setRunError(errText(e));
        timerRef.current = window.setTimeout(tick, 1000);
      }
    };
    void tick();
  };

  const start = async () => {
    if (!bridge || running || saving || !configured || !consent || !folder.trim()) return;
    genRef.current += 1;
    const gen = genRef.current;
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    runIdRef.current = null;
    setState(null); setRunError(''); setSavedPath(''); setSaveError('');
    setCancelling(false); setShown(PAGE); setProcShown(PAGE); setStarting(true);
    try {
      const { runId } = await bridge.startScan(folder.trim(), consent);
      if (gen !== genRef.current) {
        void bridge.cancelScan(runId).catch(() => undefined);
        return;
      }
      runIdRef.current = runId;
      setStarting(false);
      setState({ runId, phase: 'running', progress: { stage: 'discovering', filePath: '', filesDone: 0, filesTotal: 0, percent: 0 }, recentFiles: [], report: null, error: '' });
      poll(bridge, runId, gen);
    } catch (e) {
      if (gen !== genRef.current) return;
      setStarting(false);
      setRunError(errText(e));
    }
  };

  const cancel = async () => {
    if (!bridge || runIdRef.current === null) return;
    const gen = genRef.current;
    setCancelling(true);
    try { await bridge.cancelScan(runIdRef.current); } catch (e) {
      if (gen === genRef.current) {
        setRunError(errText(e));
        setCancelling(false);
      }
    }
  };

  const save = async () => {
    if (!bridge || runIdRef.current === null || saving || phase === 'running') return;
    const gen = genRef.current;
    setSaving(true); setSaveError('');
    try {
      const r = await bridge.saveReport(runIdRef.current);
      if (gen === genRef.current) setSavedPath(r.path);
    } catch (e) {
      if (gen === genRef.current) setSaveError(errText(e));
    } finally {
      if (gen === genRef.current) setSaving(false);
    }
  };

  const report = state?.report ?? null;
  const files = useMemo(
    () => (report?.files ?? []).map((f, i) => ({ f, i }))
      .sort((a, b) => b.f.reviewPriority - a.f.reviewPriority || a.i - b.i).map((x) => x.f),
    [report],
  );
  const percent = Math.min(100, Math.max(0, Math.round(state?.progress.percent ?? 0)));
  const stage = state?.progress.stage ?? '';
  const canStart = !!bridge && configured && consent && !!folder.trim() && !running && !saving;

  let message = 'جاهز: أدخل المجلد وأكّد الموافقة ثم اضغط START';
  if (!bridge) message = 'الفاحص المحلي غير متاح';
  else if (!configured && !configError) message = 'جارٍ قراءة إعدادات المجلد الافتراضي...';
  else if (starting) message = 'جارٍ بدء الفحص المحلي...';
  else if (phase === 'running') {
    message = cancelling ? 'جارٍ الإلغاء... بانتظار توقف الفحص' : stage === 'discovering' || percent === 0 && !state?.progress.filesTotal
      ? 'جارٍ اكتشاف الملفات والعمليات...'
      : stage === 'processes'
        ? 'جارٍ جرد العمليات المحلية...'
      : `جارٍ الفحص: ${state?.progress.filesDone ?? 0} من ${state?.progress.filesTotal ?? 0} · ${percent}%`;
  } else if (phase === 'done') message = report?.complete ? 'اكتمل الفحص المحلي.' : 'انتهى الفحص بنتائج جزئية.';
  else if (phase === 'cancelled') message = 'تم إلغاء الفحص. النتائج المعروضة جزئية إن وُجدت.';
  else if (phase === 'error') message = `تعذّر الفحص: ${state?.error || 'خطأ غير معروف'}`;

  const finished = phase === 'done' || phase === 'cancelled' || phase === 'error';
  const partial = !!report && (phase !== 'done' || !report.complete);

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
          <p className="scan-description">فحص محلي لقائمة ملفات المجلد المحدد وعمليات الجهاز الجارية.</p>

          {bridgeError && (
            <p className="scan-error" role="alert" dir="rtl" data-testid="text-bridge-error">{bridgeError}</p>
          )}
          {configError && (
            <p className="scan-error" role="alert" dir="rtl" data-testid="text-config-error">تعذّر قراءة الإعدادات: {configError}</p>
          )}

          <div className="scan-config" dir="rtl">
            <label className="scan-config-label" htmlFor="scan-folder">مجلد الفحص</label>
            <input
              id="scan-folder"
              className="scan-config-input"
              dir="ltr"
              type="text"
              value={folder}
              onChange={(e) => setFolder(e.target.value)}
              disabled={!bridge || running}
              spellCheck={false}
              autoComplete="off"
              data-testid="input-scan-folder"
            />
            <label className="scan-consent">
              <input id="checkbox-scan-consent" type="checkbox" checked={consent} onChange={(e) => setConsent(e.target.checked)} disabled={!bridge || running} data-testid="checkbox-scan-consent" />
              <span>أوافق على قراءة أسماء الملفات وأحجامها وبصماتها وقائمة العمليات على هذا الجهاز فقط.</span>
            </label>
          </div>

          <div className="scan-dial">
            <svg className="scan-ring" viewBox="0 0 240 240" role="progressbar" aria-label="تقدم الفحص المحلي" aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}>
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
                strokeDashoffset={CIRCUMFERENCE * (1 - percent / 100)}
              />
            </svg>
            <button
              id="button-start-scan"
              className="scan-start-button"
              type="button"
              onClick={() => void start()}
              disabled={!canStart}
              aria-label="START — بدء الفحص المحلي"
              data-testid="button-start-scan"
            >
              <span className="scan-start-label">START</span>
              <span id="text-scan-progress" className="scan-progress-value" data-testid="text-scan-progress">
                {String(percent).padStart(2, '0')}%
              </span>
            </button>
          </div>

          <div className="scan-actions">
            {phase === 'running' && (
              <button id="button-cancel-scan" type="button" className="scan-action" onClick={() => void cancel()} disabled={cancelling} data-testid="button-cancel-scan">
                {cancelling ? 'جارٍ الإلغاء' : 'إلغاء'}
              </button>
            )}
            {finished && report && (
              <button id="button-save-report" type="button" className="scan-action" onClick={() => void save()} disabled={saving} data-testid="button-save-report">
                {saving ? 'جارٍ الحفظ' : 'حفظ التقرير JSON'}
              </button>
            )}
          </div>

          <p id="status-scan" className="scan-status" role="status" dir="rtl" data-testid="status-scan">{message}</p>
          {runError && <p id="text-run-error" className="scan-error" role="alert" dir="rtl" data-testid="text-run-error">{runError}</p>}
          {savedPath && <p className="scan-saved" dir="rtl" data-testid="text-saved-path">تم حفظ التقرير في: <span id="text-saved-path" dir="ltr">{savedPath}</span></p>}
          {saveError && <p className="scan-error" role="alert" dir="rtl" data-testid="text-save-error">تعذّر الحفظ: {saveError}</p>}
          <p id="scan-disclaimer" className="scan-disclaimer" dir="rtl">
            أولوية المراجعة ليست حكمًا بوجود برمجية خبيثة، ولا تعني أي نتيجة أن الملف آمن.
          </p>

          {phase === 'running' && state && (
            <ul id="list-scan-files" className="scan-files" dir="rtl" aria-label="آخر الملفات" data-testid="list-scan-files">
              {state.recentFiles.map((p, i) => (
                <li key={`${i}-${p}`} className="scan-file is-done">
                  <span className="scan-file-name" dir="ltr">{p}</span>
                  <span className="scan-file-status">تم الجرد</span>
                </li>
              ))}
            </ul>
          )}

          {report && (
            <section id="section-scan-results" className="scan-results" dir="rtl" aria-labelledby="scan-results-title" data-testid="section-scan-results">
              <h3 id="scan-results-title" className="scan-results-title">
                {partial ? 'نتائج جزئية' : 'نتائج الفحص'}
              </h3>
              <p className="scan-results-note">
                الملفات: {report.fileCount} · بصمات محسوبة: {report.hashedCount} · العمليات: {report.processes.length} · مرتبة حسب أولوية المراجعة (ليست تأكيدًا لوجود برمجية خبيثة).
              </p>
              {report.warnings.length > 0 && (
                <ul id="list-scan-warnings" className="scan-warnings" data-testid="list-scan-warnings">
                  {report.warnings.map((w, i) => <li key={i}>{w}</li>)}
                </ul>
              )}
              {report.limitations.length > 0 && (
                <ul className="scan-warnings" data-testid="list-scan-limitations">
                  {report.limitations.map((w, i) => <li key={i}>{w}</li>)}
                </ul>
              )}
              {files.length === 0 ? (
                <p className="scan-results-note">لا توجد ملفات في النتائج.</p>
              ) : (
                <ol className="scan-results-list">
                  {files.slice(0, shown).map((f, i) => (
                    <li
                       id={`result-scan-file-${i}`}
                      key={`${f.path}-${i}`}
                      className="scan-result"
                      style={{ animationDelay: `${Math.min(i % PAGE, 12) * 40}ms` }}
                      data-testid={`result-scan-file-${i}`}
                    >
                      <span className="scan-file-name" dir="ltr">{f.path}</span>
                       <span className="scan-result-sev">{f.reviewReason || 'بيانات ملف — دون تقييم للخطورة'}</span>
                       <span className="scan-result-score" title="أولوية المراجعة">{f.reviewPriority > 0 ? 'للمراجعة' : 'جرد فقط'}</span>
                    </li>
                  ))}
                </ol>
              )}
              {files.length > shown && (
                <button type="button" className="scan-action scan-more" onClick={() => setShown((n) => n + PAGE)} data-testid="button-more-files">
                  عرض المزيد ({files.length - shown})
                </button>
              )}
              <details className="scan-procs">
                <summary id="toggle-processes" data-testid="toggle-processes">العمليات ({report.processes.length})</summary>
                <ul className="scan-results-list">
                  {report.processes.slice(0, procShown).map((p, i) => (
                    <li id={`result-scan-process-${i}`} key={`${p.pid}-${i}`} className="scan-result">
                      <span className="scan-file-name" dir="ltr">{p.name}</span>
                      <span className="scan-result-score" dir="ltr">PID {p.pid}</span>
                    </li>
                  ))}
                </ul>
                {report.processes.length > procShown && (
                  <button type="button" className="scan-action scan-more" onClick={() => setProcShown((n) => n + PAGE)}>
                    عرض المزيد ({report.processes.length - procShown})
                  </button>
                )}
              </details>
            </section>
          )}
        </section>
      </div>
    </main>
  );
}
