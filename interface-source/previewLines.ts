// Decorative text only. These strings are rendered, never evaluated or executed.
export const previewLines = [
  '// PC CHECKER / preview only',
  'const session = ui.preview();',
  'session.mode = "visual-only";',
  'session.theme = "violet-night";',
  'session.deviceAccess = false;',
  'session.fileAccess = false;',
  'ui.setAccent("#b581ef");',
  'ui.setSurface("midnight");',
  'ui.createWindow("checker");',
  'ui.mount("terminal");',

  '// 02 / window layout',
  'const frame = ui.getFrame();',
  'frame.setBorder("violet");',
  'frame.setRadius(10);',
  'frame.setOpacity(0.97);',
  'frame.setPadding("wide");',
  'frame.align("center");',
  'frame.resize("responsive");',
  'frame.showHeader(true);',
  'frame.render();',
] as const;