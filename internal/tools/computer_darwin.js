ObjC.import('Cocoa');
ObjC.bindFunction('CGPreflightScreenCaptureAccess', ['bool', []]);
ObjC.bindFunction('CGRequestScreenCaptureAccess', ['bool', []]);
ObjC.bindFunction('CGPreflightPostEventAccess', ['bool', []]);
ObjC.bindFunction('CGRequestPostEventAccess', ['bool', []]);
ObjC.bindFunction('CGEventCreateScrollWheelEvent2', ['id', ['id', 'unsigned int', 'unsigned int', 'int', 'int', 'int']]);
ObjC.bindFunction('CGEventKeyboardSetUnicodeString', ['void', ['void *', 'unsigned long', 'void *']]);

ObjC.bindFunction('AXIsProcessTrusted', ['bool', []]);
ObjC.bindFunction('AXUIElementCreateApplication', ['id', ['int']]);
ObjC.bindFunction('AXUIElementCopyAttributeValue', ['int', ['id', 'id', 'id *']]);
ObjC.bindFunction('AXUIElementCopyMultipleAttributeValues', ['int', ['id', 'id', 'unsigned int', 'id *']]);
ObjC.bindFunction('AXUIElementSetAttributeValue', ['int', ['id', 'id', 'id']]);

ObjC.bindFunction('AXUIElementCreateSystemWide', ['id', []]);
ObjC.bindFunction('AXUIElementCopyElementAtPosition', ['int', ['id', 'float', 'float', 'id *']]);
ObjC.bindFunction('AXUIElementGetPid', ['int', ['id', 'int *']]);

// The program macOS itself says is under a point, or 0.
function under(x, y) {
  const hit = Ref(), pid = Ref('int');
  if (!$.AXIsProcessTrusted() || $.AXUIElementCopyElementAtPosition($.AXUIElementCreateSystemWide(), x, y, hit) !== 0) return 0;
  return $.AXUIElementGetPid(hit[0], pid) === 0 ? pid[0] : 0;
}

const kinds = {
  AXButton: 'button', AXMenuButton: 'button', AXPopUpButton: 'list', AXComboBox: 'list', AXCheckBox: 'checkbox', AXRadioButton: 'choice',
  AXTextField: 'field', AXTextArea: 'field', AXSearchField: 'field', AXStaticText: 'text', AXHeading: 'text', AXLink: 'link', AXImage: 'picture',
  AXMenuItem: 'menu item', AXMenuBarItem: 'menu', AXSlider: 'slider', AXIncrementor: 'stepper', AXDisclosureTriangle: 'opener', AXCell: 'cell', AXRow: 'row',
};

// The front app's window, its menu names and any open menu, as a screen
// reader hears them. What a password field holds is never read.
function words(most) {
  const app = $.AXUIElementCreateApplication($.NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier);
  const get = name => { const r = Ref(); return $.AXUIElementCopyAttributeValue(app, $(name), r) === 0 ? r[0] : null; };
  // Apps built on a browser give their words only when asked.
  $.AXUIElementSetAttributeValue(app, $('AXManualAccessibility'), $.NSNumber.numberWithBool(true));
  const want = $(['AXRole', 'AXSubrole', 'AXTitle', 'AXDescription', 'AXValue', 'AXPlaceholderValue', 'AXPosition', 'AXSize', 'AXChildren']);
  const text = v => { const s = v.isKindOfClass($.NSString) || v.isKindOfClass($.NSNumber) ? ObjC.unwrap(v.description) : ''; return s.replace(/\s+/g, ' ').trim().slice(0, 200); };
  const pair = v => (/value = \w:(-?[\d.]+) \w:(-?[\d.]+)/.exec(ObjC.unwrap(v.description)) || []).slice(1).map(Number);
  const late = Date.now() + 5000;
  let found = [];
  const walk = (element, deep) => {
    if (found.length >= most || deep > 40 || Date.now() > late) return;
    const answer = Ref();
    if ($.AXUIElementCopyMultipleAttributeValues(element, want, 0, answer) !== 0) return;
    const all = i => answer[0].objectAtIndex(i), role = text(all(0)), at = pair(all(6)), size = pair(all(7));
    const shown = size.length === 2 && size[0] > 0 && size[1] > 0;
    if (kinds[role] && shown) {
      const secret = text(all(1)) === 'AXSecureTextField', value = secret ? '' : text(all(4));
      const name = text(all(2)) || text(all(3)) || text(all(5)) || (kinds[role] === 'text' ? value : '');
      if (name || value || kinds[role] === 'field') found.push({ kind: secret ? 'password field' : kinds[role], name: name, value: kinds[role] === 'text' ? '' : value, x: at[0] + size[0] / 2, y: at[1] + size[1] / 2 });
    }
    // A closed menu keeps its items without a size.
    if (role === 'AXMenu' && !shown) return;
    const inside = all(8);
    if (inside.isKindOfClass($.NSArray)) for (let i = 0; i < inside.count; i++) walk(inside.objectAtIndex(i), deep + 1);
  };
  for (let look = 0; look < 3; look++) {
    found = [];
    const front = get('AXFocusedWindow') || get('AXMainWindow');
    if (front) walk(front, 0);
    if (found.length > 5 || Date.now() > late) break;
    delay(0.4);
  }
  const bar = get('AXMenuBar');
  if (bar) walk(bar, 0);
  return found;
}

function windows() {
  // On screen, without the desktop itself, the front one first.
  return ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo(1 | 16, 0))) || [];
}

// A terminal is known by its identity: its name changes with the language.
const terminal = /^(com\.apple\.Terminal|com\.googlecode\.iterm2|com\.mitchellh\.ghostty|net\.kovidgoyal\.kitty|com\.github\.wez\.wezterm|org\.alacritty|dev\.warp\..*|co\.zeit\.hyper|org\.tabby|com\.raphaelamorim\.rio)$/i;
const isTerminal = pid => {
  const app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(pid);
  return !app.isNil() && terminal.test(ObjC.unwrap(app.bundleIdentifier) || '');
};
const asks = /^(SecurityAgent|UserNotificationCenter|coreauthd|universalAccessAuthWarn)$/i;

function run(argv) {
  const ask = JSON.parse(argv[0]), step = ask.step || {};
  const post = e => { $.CGEventPost(0, e); delay(0.02); };
  const held = { cmd: 0x100000, shift: 0x20000, alt: 0x80000, ctrl: 0x40000 };
  const mouse = (kind, x, y, button, count) => {
    const e = $.CGEventCreateMouseEvent($(), kind, { x: x, y: y }, button || 0);
    if (count) $.CGEventSetIntegerValueField(e, 1, count);
    post(e);
  };
  const tap = (code, flags) => {
    for (const down of [true, false]) {
      const e = $.CGEventCreateKeyboardEvent($(), code, down);
      $.CGEventSetFlags(e, flags || 0);
      post(e);
    }
  };
  const out = {};
  switch (ask.do) {
    case 'ready': {
      // The first one is the main screen; the others lie around its corner.
      const all = ObjC.unwrap($.NSScreen.screens).map(s => s.frame);
      out.areas = all.map(f => ({ x: f.origin.x, y: all[0].size.height - f.origin.y - f.size.height, width: f.size.width, height: f.size.height }));
      out.see = !!$.CGPreflightScreenCaptureAccess() || !!$.CGRequestScreenCaptureAccess();
      out.act = !ask.acts || !!$.CGPreflightPostEventAccess() || !!$.CGRequestPostEventAccess();
      break;
    }
    case 'windows': {
      const open = windows().filter(w => w.kCGWindowLayer === 0);
      out.windows = open.slice(0, 30).map(w => '- ' + w.kCGWindowOwnerName + (w.kCGWindowName ? ': ' + w.kCGWindowName : ''));
      out.apps = open.map(w => w.kCGWindowOwnerName);
      break;
    }
    case 'words': {
      out.trusted = !!$.AXIsProcessTrusted();
      out.words = out.trusted ? words(ask.most) : [];
      break;
    }
    case 'where': {
      const points = [[step.x, step.y], [step.to_x, step.to_y]].filter(p => p[0] !== undefined);
      const theirs = pid => ask.above.includes(pid) || isTerminal(pid);
      out.programs = [];
      if (points.length) {
        for (const [x, y] of points) {
          let program = 'Finder';
          // From the front down to the app's own window. What floats above it
          // (a dialog, a menu, a picture that lets the mouse through) counts
          // when macOS says the point is really its own.
          const own = under(x, y);
          for (const w of windows()) {
            const b = w.kCGWindowBounds;
            if (!(w.kCGWindowAlpha > 0 && x >= b.X && y >= b.Y && x < b.X + b.Width && y < b.Y + b.Height)) continue;
            out.host = theirs(w.kCGWindowOwnerPID);
            if (out.host || w.kCGWindowLayer === 0 || w.kCGWindowOwnerPID === own || asks.test(w.kCGWindowOwnerName)) { program = w.kCGWindowOwnerName; break; }
          }
          out.programs.push(program);
          if (out.host || asks.test(program)) break;
        }
      } else {
        const front = $.NSWorkspace.sharedWorkspace.frontmostApplication;
        const asking = windows().find(w => /^(SecurityAgent|coreauthd)$/i.test(w.kCGWindowOwnerName));
        out.programs.push(asking ? asking.kCGWindowOwnerName : ObjC.unwrap(front.localizedName) || '');
        out.host = theirs(front.processIdentifier);
      }
      break;
    }
    case 'move': mouse(5, step.x, step.y); break;
    case 'click': mouse(5, step.x, step.y); mouse(1, step.x, step.y, 0, 1); mouse(2, step.x, step.y, 0, 1); break;
    case 'right_click': mouse(5, step.x, step.y); mouse(3, step.x, step.y, 1, 1); mouse(4, step.x, step.y, 1, 1); break;
    case 'double_click':
      mouse(5, step.x, step.y);
      for (const n of [1, 2]) { mouse(1, step.x, step.y, 0, n); mouse(2, step.x, step.y, 0, n); }
      break;
    case 'drag':
      mouse(5, step.x, step.y); mouse(1, step.x, step.y, 0, 1);
      for (let i = 1; i <= 10; i++) mouse(6, step.x + (step.to_x - step.x) * i / 10, step.y + (step.to_y - step.y) * i / 10);
      mouse(2, step.to_x, step.to_y, 0, 1);
      break;
    case 'scroll':
      if (step.x !== undefined) mouse(5, step.x, step.y);
      for (let i = 0; i < 10; i++) post($.CGEventCreateScrollWheelEvent2($(), 1, 1, step.text === 'up' ? 3 : -3, 0, 0));
      break;
    case 'press': tap(ask.key, ask.held.reduce((all, name) => all | held[name], 0)); break;
    case 'type':
      for (const line of step.text.split(/(\r\n|\n|\t)/)) {
        if (line === '\t') { tap(48); continue; }
        if (line === '\n' || line === '\r\n') { tap(36); continue; }
        const letters = Array.from(line);
        for (let i = 0; i < letters.length; i += 8) {
          const data = $(letters.slice(i, i + 8).join('')).dataUsingEncoding(0x94000100);
          for (const down of [true, false]) {
            const e = $.CGEventCreateKeyboardEvent($(), 0, down);
            $.CGEventSetFlags(e, 0);
            $.CGEventKeyboardSetUnicodeString(e, data.length / 2, data.bytes);
            post(e);
          }
        }
      }
      break;
  }
  return JSON.stringify(out);
}
