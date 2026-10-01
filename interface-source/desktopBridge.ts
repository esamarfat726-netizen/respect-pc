export interface LocalFile {
  path: string;
  size: number;
  modified: string;
  sha256?: string;
  reviewReason: string;
  reviewPriority: number;
}

export interface LocalScanReport {
  startedAt: string;
  finishedAt: string;
  folder: string;
  complete: boolean;
  processes: { name: string; pid: number }[];
  files: LocalFile[];
  fileCount: number;
  hashedCount: number;
  warnings: string[];
  limitations: string[];
}

export interface LocalScanState {
  runId: number;
  phase: 'running' | 'done' | 'cancelled' | 'error';
  progress: {
    stage: string;
    filePath: string;
    filesDone: number;
    filesTotal: number;
    percent: number;
  };
  recentFiles: string[];
  report: LocalScanReport | null;
  error: string;
}

declare global {
  interface Window {
    PCCheckerDesktop?: boolean;
    pcGetConfig?: () => Promise<{ defaultFolder: string }>;
    pcStartScan?: (folder: string, consent: boolean) => Promise<{ runId: number }>;
    pcGetScanState?: (runId: number) => Promise<LocalScanState>;
    pcCancelScan?: (runId: number) => Promise<void>;
    pcSaveReport?: (runId: number) => Promise<{ path: string }>;
  }
}

export const isDesktop = () => window.PCCheckerDesktop === true;

export function desktopBridge() {
  const { pcGetConfig, pcStartScan, pcGetScanState, pcCancelScan, pcSaveReport } = window;
  if (!isDesktop() || !pcGetConfig || !pcStartScan || !pcGetScanState || !pcCancelScan || !pcSaveReport) {
    throw new Error('الفاحص المحلي متاح داخل تطبيق ويندوز فقط. هذه الواجهة لا تستطيع فحص جهازك من المتصفح.');
  }
  return { getConfig: pcGetConfig, startScan: pcStartScan, getScanState: pcGetScanState, cancelScan: pcCancelScan, saveReport: pcSaveReport };
}