/* Nod phone app — plain JS, no framework, no build step.
 *
 * Screens: S1 pair, S2 session, S3 approval sheet, S4 question sheet,
 * S5 secret sheet, S6 Mr. Code was closed.
 *
 * The device cookie is HttpOnly, so fetch and WebSocket carry it same-origin
 * automatically; the app never sees the token. A 401 (or the server closing
 * the socket because the phone was unlinked) lands on S1 with the unlinked
 * line.
 */
(function () {
  'use strict';

  var $ = function (id) { return document.getElementById(id); };

  // ---------- DOM ----------
  var screenPair = $('screen-pair');
  var screenSession = $('screen-session');
  var screenEnded = $('screen-ended');

  var pairForm = $('pair-form');
  var digitsWrap = $('digits');
  var digitInputs = Array.prototype.slice.call(digitsWrap.querySelectorAll('.digit'));
  var pairError = $('pair-error');
  var pairSubmit = $('pair-submit');
  var unlinkedLine = $('pair-unlinked');

  var projectName = $('project-name');
  var sessionMark = $('session-mark');
  var statusPill = $('status-pill');
  var statusPillText = $('status-pill-text');
  var taskLine = $('task-line');
  var planReview = $('plan-review');
  var permBadge = $('perm-badge');
  var activityEl = $('activity');
  var activityText = $('activity-text');
  var activityClock = $('activity-clock');
  var mcNotice = $('mc-notice');
  var mcChips = $('mc-chips');
  var linkBanner = $('link-banner');
  var transcript = $('transcript');
  var transcriptItems = $('transcript-items');
  var loadingState = $('loading-state');
  var emptyState = $('empty-state');
  var sheetHost = $('sheet-host');
  var newMessageBtn = $('new-message');
  var busyHelper = $('busy-helper');
  var composerInput = $('composer-input');
  var composerSend = $('composer-send');
  var commandList = $('command-list');
  var pictureBtn = $('composer-picture');
  var micBtn = $('composer-mic');
  var pictureInput = $('picture-input');
  var pictureChip = $('picture-chip');

  var sessionPicker = $('session-picker');
  var sessionList = $('session-list');
  var sessionsBtn = $('sessions-btn');
  var pairHome = $('pair-home');

  var endedStatus = $('ended-status');
  var tryAgainBtn = $('try-again');

  var tplApprove = $('tpl-approve');
  var tplQuestion = $('tpl-question');
  var tplSecret = $('tpl-secret');

  // ---------- Copy (exact words from the design) ----------
  var COPY = {
    pairing: 'Pairing…',
    pair: 'Pair',
    errWrong: "That code didn't match. Check the 6 digits in your terminal.",
    errExpired: 'That code has expired. Type /remote-control again in your terminal for a new one.',
    errRate: 'Too many tries. Wait 60 seconds and try again.',
    errNoConn: "Can't reach your computer. Check that Mr. Code is still open with /remote-control on and your phone has internet.",
    pillReady: 'Ready',
    pillWorking: 'Working',
    pillWaiting: 'Waiting for you',
    pillConnecting: 'Connecting…',
    pillLost: 'Phone link lost',
    busyHelper: 'Mr. Code is working. Your message will be queued.',
    lostBanner: 'Phone link lost — reconnecting…',
    reconnecting: 'Reconnecting…',
    composer: 'Message Mr. Code…',
    noPlan: 'No plan open',
    answeredPhone: 'You answered from your phone: ',
    answeredTerminal: 'Answered at the terminal',
    alreadyAnswered: 'This was already answered.',
    couldntSend: "Couldn't send your answer. It is still waiting — check your terminal.",
    sending: 'Sending…',
    terminalNote: 'You can also answer in your terminal.',
    orType: 'Or type another answer…',
    sendAnswer: 'Send answer',
    secretTitlePrefix: 'A key is needed · ',
    secretNote: 'Only dots show. The commands on your computer use it; the model never sees it. It is kept only in the project\'s .env, if the app needs it.',
    secretType: 'You can also type it in your terminal.',
    useKey: 'Use this key',
    terminalOnly: 'Type it in your terminal.',
    pasteKey: 'Paste the key here',
    keyGiven: 'key given',
    hide: 'Hide',
    messageBack: 'Not sent, or no answer came back. Your message is in the box again.',
    notSent: 'Not sent. Check your connection and tap again.',
    closedThere: 'This closed in your terminal.',
    nothingMatches: 'Nothing matches.',
    micFailed: 'The mic could not start here. The mic on your keyboard works in this box too.',
    listening: 'Listening… tap the mic to stop',
    pictureTooBig: 'That picture is too big to send.',
    pictureUnread: 'That file could not be read as a picture.',
    pictureLost: 'The earlier picture was not sent. Attach it again to send it.',
    show: 'Show',
    defaultWord: 'default',
    summaryWarning: ' Warning: this step cannot be undone.',
    summaryUndo: ' This can be undone with /undo.',
    summaryDefault: 'Default choice: ',
    looking: 'Looking for Mr. Code…',
    stillClosed: 'Still closed. Start Mr. Code and type /remote-control in your project folder.',
    endedNoConn: "Can't reach your computer.",
    tryAgain: 'Try again',
    choose: 'Choose a session',
    waitingForYou: 'Waiting for you'
  };

  // ---------- State ----------
  var state = {
    screen: 'boot',           // boot | pair | session | ended
    everPaired: false,        // paired or opened a session during this page load
    unlinked: false,          // show the unlinked line on S1
    snapshot: null,
    ws: null,
    wsOpen: false,
    wsEverOpened: false,
    sawLiveSession: false,
    connecting: true,
    retryIndex: 0,
    retryTimer: null,
    deadTimer: null,
    lastSeen: 0,
    pairing: false,
    // Pending phone messages: {id, text, accepted}
    pending: [],
    backSeen: {},
    nextPendingId: 1,
    // Ask sheet
    ask: null,                // the ask currently shown (object)
    askMode: null,            // 'approve' | 'question' | 'secret' | null
    askKey: null,
    askContent: null,         // fingerprint of the card's content (rebuild when it changes)
    askSend: false,
    askNoticeTimer: null,
    askGoneReason: null,      // 'answered' | 'already' | null
    askDismissed: {},         // S5 OK: dismissed locally
    askCollapsed: {},         // cards the owner folded away to read the chat
    openTools: {},            // tool rows opened to show their output
    openGroups: {},           // folded runs of steps opened to show each step
    openWords: {},            // long messages to or from an advisor, opened
    askAnswered: {},          // ask key -> label answered from this phone
    localNotes: [],           // transcript lines added from this phone (survive re-render)
    renderedCount: -1,        // blocks + pending + local notes shown at the last render
    newMessageShown: false,   // the "New message ↓" pill is visible
    askLocalAnswerAt: 0,
    askLocalKey: null,
    // S6
    endedBusy: false,
    // The Mr. Code window (session) this phone views; kept across visits.
    sel: loadSel(),
    pickerOpen: false
  };

  // ---------- Sessions ----------
  // Every Mr. Code window that typed /remote-control is one session. The
  // phone views one at a time; the server names it in snapshot.sessionId,
  // and every message and answer carries it.
  function loadSel() { try { return window.localStorage.getItem('nod.sel') || ''; } catch (e) { return ''; } }
  function saveSel(id) { try { window.localStorage.setItem('nod.sel', id || ''); } catch (e) {} }
  function withSel(path) { return state.sel ? path + '?s=' + encodeURIComponent(state.sel) : path; }
  function currentSession() { return (state.snapshot && state.snapshot.sessionId) || ''; }
  function sessionsOf(snap) { return (snap && snap.sessions) || []; }
  // choosing: windows are on the link but none is chosen yet.
  function choosing(snap) { return !!(snap && !snap.sessionId && sessionsOf(snap).length > 0); }

  function pillClass(pill) {
    switch (pill) {
      case 'Ready': return 'pill--ready';
      case 'Working': return 'pill--working';
      case 'Waiting for you': return 'pill--waiting';
      default: return 'pill--lost';
    }
  }

  function renderPicker() {
    var list = sessionsOf(state.snapshot);
    sessionList.innerHTML = '';
    list.forEach(function (info) {
      var btn = makeEl('button', 'opt-btn picker__item' + (info.id === currentSession() ? ' picker__item--current' : ''));
      btn.type = 'button';
      btn.appendChild(makeEl('span', 'picker__name', info.project || 'Mr. Code'));
      var word = info.waiting ? COPY.waitingForYou : info.pill;
      btn.appendChild(makeEl('span', 'pill pill--small ' + pillClass(word), word));
      if (info.task && info.task.n > 0 && info.task.total > 0) {
        btn.appendChild(makeEl('span', 'picker__task', 'Task ' + info.task.n + ' of ' + info.task.total + ' · ' + info.task.title));
      }
      btn.addEventListener('click', function () { chooseSession(info.id); });
      sessionList.appendChild(btn);
    });
  }

  function openPicker() {
    if (sessionsOf(state.snapshot).length === 0) return;
    state.pickerOpen = true;
    renderPicker();
    sessionPicker.hidden = false;
  }

  function closePicker() {
    state.pickerOpen = false;
    state.pickerAuto = false;
    sessionPicker.hidden = true;
  }

  function chooseSession(id) {
    closePicker();
    if (id === currentSession()) return;
    state.sel = id;
    saveSel(id);
    closeSheet();
    clearSheetNotice();
    setNewMessage(false);
    state.snapshot = null;
    state.pending = [];
    state.localNotes = [];
    state.renderedCount = -1;
    transcriptItems.innerHTML = '';
    transcriptItems.removeAttribute('data-rendered');
    state.wsEverOpened = false;
    state.connecting = true;
    state.retryIndex = 0;
    refreshSessionUI();
    connect();
  }

  projectName.setAttribute('role', 'button');
  projectName.setAttribute('tabindex', '0');
  projectName.addEventListener('click', function () { if (state.screen === 'session') { openPicker(); state.pickerAuto = false; } });
  projectName.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); if (state.screen === 'session') openPicker(); }
  });
  sessionsBtn.addEventListener('click', function () {
    if (state.screen !== 'session') return;
    if (state.pickerOpen) { if (!choosing(state.snapshot)) closePicker(); return; }
    openPicker();
    state.pickerAuto = false;
  });
  // A plan that is ready and was put away opens again, as /plan review does.
  // sendCommand sends one command to the open session, as if typed there.
  function sendCommand(btn, text) {
    if (!currentSession()) return;
    btn.disabled = true;
    fetchJSON('POST', '/api/message', { session: currentSession(), text: text }, 12000).then(function (res) {
      btn.disabled = false;
      if (res.status === 401) { state.everPaired = true; goPair(true); }
      else if (res.status !== 200) note('not-sent', COPY.notSent);
      else forgetNote('not-sent');
    });
  }
  planReview.addEventListener('click', function () { sendCommand(planReview, '/plan review'); });
  // A link chip opens what the terminal's footer link opens (/shells).
  mcChips.addEventListener('click', function (e) {
    var btn = e.target.closest('[data-command]');
    if (btn) sendCommand(btn, btn.getAttribute('data-command'));
  });
  // The phone's keyboard shrinks what can be seen, and while you type the
  // phone slides what can be seen to keep the letters in view. The app sits
  // exactly on what can be seen and moves with it; it never pulls the page
  // back, so nothing fights the phone and nothing shakes.
  if (window.visualViewport) {
    var fitH = -1, fitTop = -1;
    var fitView = function () {
      var vv = window.visualViewport;
      if (vv.scale > 1.01) return; // pinch-zoomed: leave the page as it is
      var h = Math.round(vv.height), top = Math.round(vv.offsetTop);
      if (h === fitH && top === fitTop) return;
      fitH = h; fitTop = top;
      document.documentElement.style.setProperty('--app-h', h + 'px');
      document.documentElement.style.setProperty('--app-top', top + 'px');
    };
    window.visualViewport.addEventListener('resize', fitView);
    window.visualViewport.addEventListener('scroll', fitView);
    fitView();
  }
  sessionPicker.addEventListener('click', function (e) {
    if (e.target === sessionPicker && !choosing(state.snapshot)) closePicker();
  });

  // ---------- Helpers ----------
  function fetchJSON(method, url, body, timeoutMs) {
    var ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null;
    var timer = null;
    if (ctrl && timeoutMs) {
      timer = setTimeout(function () { ctrl.abort(); }, timeoutMs);
    }
    var opts = { method: method, credentials: 'same-origin', headers: {} };
    if (body !== undefined && body !== null) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    if (ctrl) opts.signal = ctrl.signal;
    return fetch(url, opts).then(function (resp) {
      if (timer) clearTimeout(timer);
      return resp.text().then(function (text) {
        var data = null;
        if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
        return { status: resp.status, data: data };
      });
    }, function (err) {
      if (timer) clearTimeout(timer);
      return { status: 0, data: null, error: err };
    });
  }

  function makeEl(tag, cls, text) {
    var el = document.createElement(tag);
    if (cls) el.className = cls;
    if (text !== undefined && text !== null) el.textContent = text;
    return el;
  }

  function isNumeric(s) { return /^[0-9]$/.test(s); }

  var LS_KEY = 'nod-paired';
  function rememberPaired() { try { window.localStorage.setItem(LS_KEY, '1'); } catch (e) {} }
  function wasLikelyPaired() { try { return window.localStorage.getItem(LS_KEY) === '1'; } catch (e) { return false; } }

  // ---------- Screen switching ----------
  function show(screen) {
    state.screen = screen;
    screenPair.hidden = screen !== 'pair';
    screenSession.hidden = screen !== 'session';
    screenEnded.hidden = screen !== 'ended';
    if (screen === 'pair') {
      unlinkedLine.hidden = !state.unlinked;
      window.setTimeout(function () { focusFirstEmptyDigit(); }, 0);
    }
    if (screen === 'session') rememberPaired();
    if (screen !== 'session') setNewMessage(false);
    document.body.setAttribute('data-screen', screen);
  }

  // ---------- S1: pairing ----------
  function codeValue() {
    return digitInputs.map(function (i) { return i.value; }).join('');
  }

  function updatePairButton() {
    var code = codeValue();
    var full = code.length === 6 && code.split('').every(isNumeric);
    pairSubmit.disabled = state.pairing || !full;
  }

  function setPairing(on) {
    state.pairing = on;
    digitInputs.forEach(function (i) { i.disabled = on; });
    pairSubmit.textContent = on ? COPY.pairing : COPY.pair;
    updatePairButton();
  }

  function clearError() { pairError.hidden = true; pairError.textContent = ''; }

  function setError(text) {
    pairError.textContent = text || '';
    pairError.hidden = !text;
  }

  function clearDigits() {
    digitInputs.forEach(function (i) { i.value = ''; });
    updatePairButton();
  }

  function focusFirstEmptyDigit() {
    if (state.screen !== 'pair') return;
    for (var i = 0; i < digitInputs.length; i++) {
      if (!digitInputs[i].value) { digitInputs[i].focus(); return; }
    }
    digitInputs[5].focus();
  }

  function fillDigits(str) {
    var nums = String(str || '').replace(/[^0-9]/g, '').slice(0, 6);
    digitInputs.forEach(function (inp, idx) { inp.value = nums.charAt(idx) || ''; });
    updatePairButton();
    if (nums.length === 6) digitInputs[5].focus();
    else if (nums.length > 0) digitInputs[nums.length].focus();
  }

  digitInputs.forEach(function (inp, idx) {
    inp.addEventListener('input', function () {
      clearError();
      var nums = (inp.value || '').replace(/[^0-9]/g, '');
      if (nums.length > 1) {
        // Several digits at once (paste, autofill, fast typing): spread from here.
        inp.value = nums.charAt(0);
        for (var j = 1; j < nums.length && idx + j < digitInputs.length; j++) {
          digitInputs[idx + j].value = nums.charAt(j);
        }
        digitInputs[Math.min(idx + nums.length, digitInputs.length - 1)].focus();
      } else {
        inp.value = nums;
        if (nums && idx < digitInputs.length - 1) digitInputs[idx + 1].focus();
      }
      updatePairButton();
    });
    inp.addEventListener('keydown', function (e) {
      if (e.key === 'Backspace') {
        if (inp.value) {
          inp.value = '';
          e.preventDefault();
        } else if (idx > 0) {
          digitInputs[idx - 1].value = '';
          digitInputs[idx - 1].focus();
          e.preventDefault();
        }
        clearError();
        updatePairButton();
      } else if (e.key === 'ArrowLeft' && idx > 0) {
        digitInputs[idx - 1].focus();
        e.preventDefault();
      } else if (e.key === 'ArrowRight' && idx < digitInputs.length - 1) {
        digitInputs[idx + 1].focus();
        e.preventDefault();
      } else if (e.key === 'Enter') {
        e.preventDefault();
        submitPair();
      }
    });
    inp.addEventListener('focus', function () { if (inp.select) inp.select(); });
    inp.addEventListener('paste', function (e) {
      var clip = e.clipboardData || window.clipboardData;
      var text = clip ? clip.getData('text') : '';
      if (text) {
        e.preventDefault();
        clearError();
        fillDigits(text);
      }
    });
  });

  pairForm.addEventListener('submit', function (e) {
    e.preventDefault();
    submitPair();
  });

  function submitPair() {
    if (state.pairing) return;
    var code = codeValue();
    if (code.length !== 6 || !code.split('').every(isNumeric)) return;
    clearError();
    setPairing(true);
    fetchJSON('POST', '/api/pair', { code: code }, 15000).then(function (res) {
      if (res.status === 200 && res.data && res.data.ok) {
        state.everPaired = true;
        state.unlinked = false;
        setPairing(false);
        clearDigits();
        state.connecting = true;
        state.retryIndex = 0;
        state.wsEverOpened = false;
        state.localNotes = [];
        state.askAnswered = {};
        state.askDismissed = {};
        openSessionScreen();
        connect();
        return;
      }
      setPairing(false);
      var err = res.data && res.data.error;
      if (res.status === 0) {
        setError(COPY.errNoConn);
      } else if (err === 'expired') {
        setError(COPY.errExpired);
        clearDigits();
      } else if (err === 'rate_limited') {
        setError(COPY.errRate);
      } else if (err === 'wrong') {
        setError(COPY.errWrong);
        clearDigits();
      } else {
        setError(COPY.errNoConn);
      }
      focusFirstEmptyDigit();
    });
  }

  function goPair(unlinked) {
    state.unlinked = !!unlinked;
    stopConnection();
    state.snapshot = null;
    closeSheet();
    clearSheetNotice();
    state.connecting = false;
    state.retryIndex = 0;
    state.wsEverOpened = false;
    state.sawLiveSession = false;
    state.pending = [];
    state.localNotes = [];
    state.renderedCount = -1;
    setNewMessage(false);
    transcriptItems.innerHTML = '';
    transcriptItems.removeAttribute('data-rendered');
    closePicker();
    show('pair');
    pairHome.hidden = !wantsHomeScreenHint();
    setPairing(false);
    clearDigits();
    updatePairButton();
  }

  // ---------- S2: session ----------
  function openSessionScreen() {
    if (state.screen !== 'session') show('session');
    refreshSessionUI();
  }

  function pillFor() {
    var snap = state.snapshot;
    if (!state.wsOpen) {
      if (state.connecting || !state.wsEverOpened) return { text: COPY.pillConnecting, cls: 'pill--connecting' };
      return { text: COPY.pillLost, cls: 'pill--lost' };
    }
    if (!snap) return { text: COPY.pillConnecting, cls: 'pill--connecting' };
    if (choosing(snap)) return { text: sessionsOf(snap).length + (sessionsOf(snap).length === 1 ? ' session' : ' sessions'), cls: 'pill--connecting' };
    if (!snap.linkAlive) return { text: COPY.pillLost, cls: 'pill--lost' };
    switch (snap.pill) {
      case 'Working': return { text: COPY.pillWorking, cls: 'pill--working' };
      case 'Waiting for you': return { text: COPY.pillWaiting, cls: 'pill--waiting' };
      case 'Phone link lost': return { text: COPY.pillLost, cls: 'pill--lost' };
      case 'Ready': return { text: COPY.pillReady, cls: 'pill--ready' };
      default:
        return snap.busy
          ? { text: COPY.pillWorking, cls: 'pill--working' }
          : { text: COPY.pillReady, cls: 'pill--ready' };
    }
  }

  function setPill() {
    var p = pillFor();
    statusPillText.textContent = p.text;
    statusPill.className = 'pill ' + p.cls;
    statusPill.setAttribute('aria-label', 'Status: ' + p.text);
    if (sessionMark) {
      var markCls = 'brand-mark brand-mark--session';
      if (p.cls === 'pill--working') markCls += ' brand-mark--working';
      else if (p.cls === 'pill--connecting' || p.cls === 'pill--lost') markCls += ' brand-mark--dim';
      sessionMark.className = markCls;
    }
  }

  function setNewMessage(shown) {
    state.newMessageShown = !!shown;
    if (newMessageBtn) newMessageBtn.hidden = !shown;
  }

  function linkLostOnScreen() {
    // WS down after the first connection, or the bridge (Mr. Code) is gone.
    if (!state.wsOpen) return state.wsEverOpened || !state.connecting;
    if (choosing(state.snapshot)) return false;
    return !!(state.snapshot && !state.snapshot.linkAlive);
  }

  function refreshSessionUI() {
    var snap = state.snapshot;
    if (state.screen !== 'session') return;

    setPill();

    var list = sessionsOf(snap);
    var picking = choosing(snap);
    var name = picking ? COPY.choose : ((snap && snap.project) ? snap.project : 'Mr. Code');
    projectName.textContent = list.length > 1 || picking ? name + ' \u25BE' : name;
    projectName.setAttribute('title', name);
    var othersWaiting = list.some(function (i) { return i.waiting && i.id !== currentSession(); });
    projectName.classList.toggle('topbar__project--others-waiting', othersWaiting);
    sessionsBtn.classList.toggle('menu-btn--others-waiting', othersWaiting);
    if (picking && !state.pickerOpen) { openPicker(); state.pickerAuto = true; }
    else if (!picking && state.pickerOpen && state.pickerAuto) closePicker();
    else if (state.pickerOpen) renderPicker();

    // What Mr. Code's header and footer say, drawn the app's way.
    var facts = (!picking && snap && snap.facts) || null;
    renderFacts(facts);
    planReview.hidden = !(facts && facts.planWaiting && state.wsOpen);

    if (snap && snap.task && snap.task.n > 0 && snap.task.total > 0) {
      taskLine.textContent = 'Task ' + snap.task.n + ' of ' + snap.task.total + ' · ' + snap.task.title +
        (snap.busy && snap.task.served ? ' · ' + snap.task.served : '');
    } else {
      taskLine.textContent = COPY.noPlan;
    }
    // A plan that waits for an answer is no plan open yet, but not none either.
    taskLine.hidden = !!(!planReview.hidden || (snap && snap.ask)) && !(snap && snap.task && snap.task.n > 0);

    var lost = linkLostOnScreen();
    linkBanner.textContent = COPY.lostBanner;
    linkBanner.hidden = !lost;

    var canType = state.wsOpen && !lost && !!currentSession();
    composerInput.disabled = !canType;
    composerInput.placeholder = lost ? COPY.reconnecting : (listening ? COPY.listening : choosing(snap) ? COPY.choose : COPY.composer);
    composerSend.disabled = !canType || (composerInput.value.trim().length === 0 && !picture);
    pictureBtn.disabled = !canType;
    micBtn.disabled = !canType;
    if (!canType) stopMic();

    busyHelper.hidden = !(snap && snap.busy && canType);
    busyHelper.textContent = COPY.busyHelper;

    var blocks = (snap && snap.blocks) || [];
    var noSnapshotYet = !snap || (!state.wsEverOpened && state.connecting) || (!state.wsEverOpened && !state.wsOpen);
    if (noSnapshotYet) {
      loadingState.hidden = false;
      emptyState.hidden = true;
    } else {
      loadingState.hidden = true;
      emptyState.hidden = blocks.length > 0 || state.pending.length > 0 || !!state.ask || choosing(snap);
    }

    renderTranscript(snap);
    renderAskSheet(snap);
  }

  function toolRowClass(block) {
    var st = String(block.toolState || '').toLowerCase();
    if (st === 'running') return 'running';
    if (st === 'done') return 'done';
    if (st === 'failed') return 'failed';
    if (st === 'declined') return 'declined';
    if (st === 'interrupted') return 'interrupted';
    return '';
  }

  function toolRowParts(block) {
    var raw = String(block.title || '').replace(/\s+/g, ' ').trim();
    var lower = raw.toLowerCase();
    if (lower.indexOf('running') === 0) return { title: raw, state: '', sep: '' };
    var word = '';
    switch (block.toolState) {
      case 'Running': word = 'running'; break;
      case 'Done': word = 'done'; break;
      case 'Failed': word = 'failed'; break;
      case 'Interrupted': word = 'interrupted'; break;
      case 'declined': word = 'declined'; break;
      default: word = block.toolState ? String(block.toolState).toLowerCase() : '';
    }
    if (word === 'done' && block.body && /\(exit 0\)\s*$|^exit 0$/i.test(String(block.body).trim())) {
      return { title: raw, sep: ' · ', state: block.clock ? 'exit 0 · ' + block.clock : 'exit 0' };
    }
    // A finished step says how and when it ended: "done at 14:32".
    if (block.clock) return { title: raw, sep: ' · ', state: block.clock };
    return word ? { title: raw, sep: ' · ', state: word } : { title: raw, sep: '', state: '' };
  }

  // The row's parts joined, for its title.
  function toolRowText(block) {
    var p = toolRowParts(block);
    return p.title + (p.state ? p.sep + p.state : '');
  }

  // toolRowEl is the step's one line; when the step has output, tapping the
  // line opens it below (and the choice holds while the chat updates).
  function toolRowEl(block, key) {
    var row = toolLineEl(block);
    var out = String(block.body || '').replace(/\s+$/, '');
    var detail = String(block.detail || '').trim();
    if (!out && !detail) return row;
    var wrap = makeEl('div', 'toolblock');
    // What the step did (who ran it, the command, Main's words to a
    // Coder or advisor) comes first, then what came back.
    var opened = makeEl('div', 'toolrow__opened');
    if (detail) opened.appendChild(makeEl('div', 'toolrow__detail', detail));
    if (out) opened.appendChild(makeEl('pre', 'toolrow__out', out));
    openable(row, opened, state.openTools, key);
    wrap.appendChild(row);
    wrap.appendChild(opened);
    return wrap;
  }

  // openable makes a line a button that shows or hides what is under it; the
  // choice is kept in open[key] while the chat updates. brief, when given, is
  // what shows in its place while it is closed.
  function openable(row, under, open, key, brief) {
    row.classList.add('toolrow--openable');
    row.setAttribute('role', 'button');
    row.setAttribute('tabindex', '0');
    function apply() {
      under.hidden = !open[key];
      if (brief) brief.hidden = !!open[key];
      row.setAttribute('aria-expanded', open[key] ? 'true' : 'false');
    }
    function flip() { open[key] = !open[key]; apply(); }
    row.addEventListener('click', flip);
    row.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); flip(); }
    });
    apply();
  }

  // toolGroupEl is a run of steps folded into one line, as the terminal
  // shows it; tapping it lists each step, and each step opens on its own.
  function toolGroupEl(blocks, from, size) {
    var first = blocks[from] || {};
    var last = blocks[from + size - 1] || {};
    var cls = toolRowClass(last) === 'running' ? 'running' : 'done';
    var row = makeEl('div', 'toolrow toolrow--group toolrow--' + cls);
    row.appendChild(makeEl('span', 'toolrow__dot'));
    row.appendChild(makeEl('span', 'toolrow__title', first.group));
    var steps = makeEl('div', 'toolgroup__steps');
    for (var k = from; k < from + size; k++) {
      steps.appendChild(toolRowEl(blocks[k] || {}, k + ':' + ((blocks[k] || {}).title || '')));
    }
    var wrap = makeEl('div', 'toolblock');
    openable(row, steps, state.openGroups, from + ':' + (first.title || ''));
    wrap.appendChild(row);
    wrap.appendChild(steps);
    return wrap;
  }

  // foldedWordsEl is a long message to or from an advisor: who and when, and
  // its first lines; tapping the line opens it whole, as in the terminal.
  function foldedWordsEl(block) {
    var title = String(block.title || '').trim();
    var row = makeEl('div', 'toolrow toolrow--words');
    row.appendChild(makeEl('span', 'toolrow__title', title + (block.clock ? ' · ' + block.clock : '')));
    var first = makeEl('div', 'words__first', block.fold.replace(/\*\*|`|^#+\s+/gm, ''));
    first.addEventListener('click', function () { row.click(); });
    var whole = markdownEl(block.body || '');
    var wrap = makeEl('div', 'toolblock words');
    openable(row, whole, state.openWords, title + '|' + (block.clock || '') + '|' + block.fold, first);
    wrap.appendChild(row);
    wrap.appendChild(first);
    wrap.appendChild(whole);
    return wrap;
  }

  // thinkingEl is the model's thinking, or a step that runs and has something
  // to show: open with its newest words while it
  // thinks, its last lines when it is done. A tap shows all of it.
  function thinkingEl(block, at) {
    var running = toolRowClass(block) === 'running';
    var thinks = block.tool === 'thinking';
    var key = 'think:' + at;
    var box = makeEl('div', 'think' + (running ? ' think--running' : '') + (thinks ? '' : ' think--step think--' + toolRowClass(block)));
    var head = makeEl('div', 'think__head');
    head.setAttribute('role', 'button');
    head.setAttribute('tabindex', '0');
    head.appendChild(makeEl('span', 'think__title', !thinks ? block.title : running ? 'Thinking' : 'Thought'));
    if (block.clock) head.appendChild(makeEl('span', 'think__took', block.clock));
    var body = makeEl('div', 'think__body');
    if (block.lines) body.style.setProperty('--lines', block.lines);
    var said = String(block.body || '').trim();
    var words = makeEl('div', 'think__words');
    body.appendChild(words);
    function apply() {
      var open = !!state.openTools[key];
      box.classList.toggle('think--open', open);
      // Its few last lines have no room for empty ones.
      if (thinks) words.textContent = running || open ? said : said.replace(/\n\s*\n/g, '\n');
      else stepWords(words, open ? [block.detail, said].filter(Boolean).join('\n') : running ? said : block.fold);
      head.setAttribute('aria-expanded', open ? 'true' : 'false');
    }
    function flip() { state.openTools[key] = !state.openTools[key]; apply(); }
    box.addEventListener('click', flip);
    head.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); flip(); }
    });
    apply();
    box.appendChild(head);
    box.appendChild(body);
    return box;
  }

  // stepWords shows a step's lines: in a change, what went out and what came in.
  function stepWords(el, text) {
    el.textContent = '';
    var change = /^[+-]/.test(text) || text.indexOf('\n@@ ') >= 0;
    text.split('\n').forEach(function (line) {
      var cls = !change || /^(\+\+\+|---)/.test(line) ? '' : line[0] === '+' ? 'line--in' : line[0] === '-' ? 'line--out' : '';
      el.appendChild(makeEl('div', cls, line || ' '));
    });
  }

  function toolLineEl(block) {
    var parts = toolRowParts(block);
    var cls = toolRowClass(block);
    var row = makeEl('div', 'toolrow' + (cls ? ' toolrow--' + cls : ''));
    row.appendChild(makeEl('span', 'toolrow__dot'));
    row.appendChild(makeEl('span', 'toolrow__title', parts.title));
    if (parts.state) {
      row.appendChild(makeEl('span', 'toolrow__sep', parts.sep));
      row.appendChild(makeEl('span', 'toolrow__state', parts.state));
    }
    row.setAttribute('title', toolRowText(block));
    return row;
  }

  // markdownEl draws Mr. Code's reply with the few marks it uses: ``` code
  // blocks, # headings, - and 1. lists, `code` and **bold**. Built from DOM
  // nodes only (never innerHTML), so nothing in a reply can run as code.
  function markdownEl(text) {
    var root = makeEl('div', 'msg__text md');
    var lines = String(text).split('\n');
    var para = null;
    var list = null;
    function inline(el, s) {
      var re = /(`[^`]+`|\*\*[^*]+\*\*)/g;
      var last = 0, m;
      while ((m = re.exec(s)) !== null) {
        if (m.index > last) el.appendChild(document.createTextNode(s.slice(last, m.index)));
        var t = m[0];
        if (t.charAt(0) === '`') el.appendChild(makeEl('code', 'md-code', t.slice(1, -1)));
        else el.appendChild(makeEl('strong', '', t.slice(2, -2)));
        last = m.index + t.length;
      }
      if (last < s.length) el.appendChild(document.createTextNode(s.slice(last)));
      return el;
    }
    function endBlocks() { para = null; list = null; }
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i];
      var fence = /^\s*```/.test(line);
      if (fence) {
        endBlocks();
        var code = [];
        for (i++; i < lines.length && !/^\s*```/.test(lines[i]); i++) code.push(lines[i]);
        root.appendChild(makeEl('pre', 'md-pre', code.join('\n')));
        continue;
      }
      if (!line.trim()) {
        var next = lines[i + 1] || '';
        if (list && /^\s*(?:[-*•]|\d+[.)])\s+/.test(next)) continue;
        endBlocks();
        continue;
      }
      var h = /^(#{1,6})\s+(.*)$/.exec(line);
      if (h) { endBlocks(); root.appendChild(inline(makeEl('div', 'md-h'), h[2])); continue; }
      var li = /^\s*(?:[-*•]|(\d+)[.)])\s+(.*)$/.exec(line);
      if (li) {
        var tag = li[1] ? 'ol' : 'ul';
        if (!list || list.tagName.toLowerCase() !== tag) {
          para = null;
          list = makeEl(tag, 'md-list');
          if (li[1] && li[1] !== '1') list.setAttribute('start', li[1]);
          root.appendChild(list);
        }
        list.appendChild(inline(makeEl('li', ''), li[2]));
        continue;
      }
      list = null;
      if (!para) { para = makeEl('p', 'md-p'); root.appendChild(para); }
      else para.appendChild(document.createTextNode('\n'));
      inline(para, line);
    }
    return root;
  }

  function pendingBubble(pend, accepted) {
    var u = makeEl('div', 'msg msg--user msg--pending');
    u.appendChild(makeEl('span', 'msg__label', 'You'));
    u.appendChild(makeEl('span', 'msg__text', pend.text));
    var meta = makeEl('span', 'msg__meta' + (accepted ? ' msg__meta--tick' : ''), accepted ? '✓' : '◷');
    meta.setAttribute('aria-label', accepted ? 'Sent' : 'Sending');
    u.appendChild(meta);
    return u;
  }

  // sameWords: the block a message of this phone became. A picture is named
  // before the words that came with it.
  function sameWords(pend, body) {
    body = String(body || '').trim();
    return body === pend.text || !!pend.picture && body.slice(-pend.text.length) === pend.text;
  }

  function saidBefore(pend) {
    var blocks = (state.snapshot && state.snapshot.blocks) || [];
    return blocks.filter(function (b) { return b.kind === 'user' && sameWords(pend, b.body); }).length;
  }

  function renderTranscript(snap) {
    var blocks = (snap && snap.blocks) || [];
    var nearBottom = transcript.scrollHeight - transcript.scrollTop - transcript.clientHeight < 90;
    var firstRender = transcriptItems.getAttribute('data-rendered') !== '1';

    var frag = document.createDocumentFragment();
    var renderedPending = {}, met = {};

    for (var i = 0; i < blocks.length; i++) {
      var b = blocks[i] || {};
      if (b.kind === 'user') {
        var matched = -1;
        for (var p = 0; p < state.pending.length; p++) {
          if (!renderedPending[p] && sameWords(state.pending[p], b.body)) {
            // The same words sent earlier are that message, not this one.
            met[p] = (met[p] || 0) + 1;
            if (met[p] <= state.pending[p].before) continue;
            matched = p;
            break;
          }
        }
        if (matched >= 0) {
          renderedPending[matched] = true;
          frag.appendChild(pendingBubble(state.pending[matched], true));
          continue;
        }
        var u = makeEl('div', 'msg msg--user');
        u.appendChild(makeEl('span', 'msg__label', b.clock ? 'You · ' + b.clock : 'You'));
        u.appendChild(makeEl('span', 'msg__text', b.body || b.title || ''));
        frag.appendChild(u);
      } else if (b.kind === 'assistant') {
        var a = makeEl('div', 'msg msg--assistant');
        a.appendChild(makeEl('span', 'msg__label', (b.title || 'Mr. Code') + (b.clock ? ' · ' + b.clock : '')));
        a.appendChild(markdownEl(b.body || ''));
        if (b.streaming) {
          a.appendChild(makeEl('span', 'msg__caret', ''));
          a.setAttribute('aria-live', 'polite');
        }
        frag.appendChild(a);
      } else if (b.tool === 'thinking' || b.kind === 'tool' && !b.group && (b.fold || toolRowClass(b) === 'running' && String(b.body || '').trim())) {
        frag.appendChild(thinkingEl(b, i));
      } else if (b.kind === 'tool' && b.group && b.groupSize > 0) {
        var size = Math.min(b.groupSize, blocks.length - i);
        frag.appendChild(toolGroupEl(blocks, i, size));
        i += size - 1;
      } else if (b.kind === 'tool') {
        frag.appendChild(toolRowEl(b, i + ':' + (b.title || '')));
      } else if (b.fold) {
        frag.appendChild(foldedWordsEl(b));
      } else if (b.kind === 'notice') {
        var n = makeEl('div', 'notice');
        var title = String(b.title || '').trim();
        var body = String(b.body || '').trim();
        if (title && body && title.toLowerCase() !== body.toLowerCase()) {
          n.appendChild(makeEl('span', 'notice__title', title + ' · '));
          n.appendChild(document.createTextNode(body));
        } else {
          n.textContent = body || title;
        }
        if (b.clock) n.appendChild(makeEl('span', 'notice__clock', ' · ' + b.clock));
        frag.appendChild(n);
      } else {
        if (b.body || b.title) frag.appendChild(makeEl('div', 'notice', b.body || b.title));
      }
    }

    for (var q = 0; q < state.pending.length; q++) {
      if (!renderedPending[q]) frag.appendChild(pendingBubble(state.pending[q], state.pending[q].accepted));
    }
    for (var n2 = 0; n2 < state.localNotes.length; n2++) {
      frag.appendChild(makeEl('div', 'line', state.localNotes[n2].text));
    }

    var count = blocks.length + state.pending.length + state.localNotes.length;
    // A long chat keeps its number of blocks: its first one moving on is
    // what says something new came.
    var first = blocks.length ? [blocks[0].kind, blocks[0].title, blocks[0].clock || '', String(blocks[0].body || '').slice(0, 120)].join('|') : '';
    var grew = state.renderedCount >= 0 && (count > state.renderedCount || first !== state.renderedFirst);
    state.renderedCount = count;
    state.renderedFirst = first;

    transcriptItems.innerHTML = '';
    transcriptItems.appendChild(frag);
    transcriptItems.setAttribute('data-rendered', '1');
    if (firstRender || nearBottom) {
      setNewMessage(false);
      transcript.scrollTop = transcript.scrollHeight;
    } else if (grew) {
      // The reader is scrolled up and something new arrived: offer a jump.
      setNewMessage(true);
    }
  }

  function scrollToBottom() {
    transcript.scrollTop = transcript.scrollHeight;
  }

  transcript.addEventListener('scroll', function () {
    if (state.screen !== 'session') return;
    var nearBottom = transcript.scrollHeight - transcript.scrollTop - transcript.clientHeight < 90;
    if (nearBottom && state.newMessageShown) setNewMessage(false);
  });

  // ---------- Composer ----------
  function autoGrow() {
    composerInput.style.height = 'auto';
    // About five lines (5 × 1.5 line-height on 1rem) then it scrolls.
    var cap = Math.round(parseFloat(getComputedStyle(composerInput).lineHeight || 24) * 5);
    if (!isFinite(cap) || cap <= 0) cap = 120;
    composerInput.style.height = Math.min(composerInput.scrollHeight, cap) + 'px';
  }

  composerInput.addEventListener('input', function () {
    autoGrow();
    refreshSessionUI();
    showCommands();
  });

  composerInput.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      sendMessage();
    }
  });

  // showCommands lists the window's slash commands while the message starts
  // with "/" and is one word; a tap puts the command in the box.
  function showCommands() {
    var text = composerInput.value;
    var cmds = (state.snapshot && state.snapshot.commands) || [];
    if (!cmds.length || text.charAt(0) !== '/' || /\s/.test(text)) {
      commandList.hidden = true;
      commandList.innerHTML = '';
      return;
    }
    var word = text.toLowerCase();
    var hits = cmds.filter(function (c) { return ('/' + c.name).toLowerCase().indexOf(word) === 0; });
    commandList.innerHTML = '';
    hits.slice(0, 40).forEach(function (c) {
      var row = makeEl('button', 'command-row');
      row.type = 'button';
      row.setAttribute('role', 'option');
      row.appendChild(makeEl('span', 'command-row__name', '/' + c.name));
      if (c.description) row.appendChild(makeEl('span', 'command-row__about', c.description));
      row.addEventListener('click', function () {
        composerInput.value = '/' + c.name + ' ';
        commandList.hidden = true;
        autoGrow();
        refreshSessionUI();
        composerInput.focus();
      });
      commandList.appendChild(row);
    });
    commandList.hidden = hits.length === 0;
  }

  // A picture goes with the next message. It is made smaller first, so a
  // phone photo is a few hundred kilobytes, not many megabytes.
  var picture = null;
  pictureBtn.addEventListener('click', function () { pictureInput.click(); });
  pictureInput.addEventListener('change', function () {
    var file = pictureInput.files && pictureInput.files[0];
    pictureInput.value = '';
    if (!file) return;
    shrinkPicture(file).then(function (p) {
      picture = p;
      pictureChip.querySelector('[data-picture-name]').textContent = p.name;
      pictureChip.hidden = false;
      refreshSessionUI();
    }, function (why) { note('picture', why); });
  });
  pictureChip.querySelector('[data-picture-clear]').addEventListener('click', function () {
    picture = null;
    pictureChip.hidden = true;
    refreshSessionUI();
  });

  function shrinkPicture(file) {
    return new Promise(function (resolve, reject) {
      var url = URL.createObjectURL(file);
      var img = new Image();
      img.onload = function () {
        var scale = Math.min(1, 1600 / Math.max(img.width, img.height));
        var canvas = document.createElement('canvas');
        canvas.width = Math.max(1, Math.round(img.width * scale));
        canvas.height = Math.max(1, Math.round(img.height * scale));
        canvas.getContext('2d').drawImage(img, 0, 0, canvas.width, canvas.height);
        URL.revokeObjectURL(url);
        var data = canvas.toDataURL('image/jpeg', 0.85).split(',')[1] || '';
        if (!data || data.length > 3 * 1024 * 1024) { reject(COPY.pictureTooBig); return; }
        var name = (file.name || 'photo').replace(/\.[^.]*$/, '') + '.jpg';
        resolve({ data: data, name: name });
      };
      img.onerror = function () { URL.revokeObjectURL(url); reject(COPY.pictureUnread); };
      img.src = url;
    });
  }

  // The phone's own speech service writes what is said into the box; nothing is
  // sent until Send is tapped.
  var Speech = window.SpeechRecognition || window.webkitSpeechRecognition;
  var listening = null;
  micBtn.hidden = !Speech;

  function micShows(on) {
    micBtn.setAttribute('aria-pressed', on ? 'true' : 'false');
    refreshSessionUI();
  }

  function stopMic() {
    if (!listening) return;
    var was = listening;
    listening = null;
    was.stop();
    micShows(false);
  }

  function startMic() {
    var hear = new Speech();
    var before = composerInput.value.replace(/\s+$/, '');
    hear.lang = navigator.language || 'en-US';
    hear.continuous = true;
    hear.interimResults = true;
    hear.onresult = function (e) {
      if (listening !== hear) return;
      var said = '';
      for (var i = 0; i < e.results.length; i++) said += e.results[i][0].transcript;
      composerInput.value = before + (before && said ? ' ' : '') + said.replace(/^\s+/, '');
      autoGrow();
      refreshSessionUI();
    };
    hear.onerror = function (e) {
      if (e.error === 'no-speech' || e.error === 'aborted') return;
      state.localNotes = state.localNotes.filter(function (n) { return n.key !== 'mic'; });
      state.localNotes.push({ key: 'mic', text: COPY.micFailed });
    };
    hear.onend = function () {
      if (listening !== hear) return;
      listening = null;
      micShows(false);
    };
    listening = hear;
    try { hear.start(); } catch (e) { hear.onerror(e); listening = null; }
    micShows(!!listening);
  }

  micBtn.addEventListener('click', function () {
    if (listening) stopMic(); else startMic();
  });
  // Typing takes the box back from the mic.
  composerInput.addEventListener('input', stopMic);

  composerSend.addEventListener('click', function () { sendMessage(); });

  // The "New message ↓" pill sits above the composer while the reader is
  // scrolled up; tapping it jumps to the latest message and hides the pill.
  if (newMessageBtn) {
    newMessageBtn.addEventListener('click', function () {
      setNewMessage(false);
      scrollToBottom();
    });
  }

  // What Mr. Code did not take returns to this phone's box, once.
  function takeBack(snap) {
    var back = snap.back;
    if (!back || !back.text || !back.n) return;
    // Kept by the browser, so a reload does not put it in the box again.
    var seen = {};
    try { seen = JSON.parse(window.localStorage.getItem('nod.back')) || {}; } catch (e) {}
    if (state.backSeen[snap.sessionId] === back.n || seen[snap.sessionId] === back.n) return;
    state.backSeen[snap.sessionId] = seen[snap.sessionId] = back.n;
    try { window.localStorage.setItem('nod.back', JSON.stringify(seen)); } catch (e) {}
    state.pending = state.pending.filter(function (p) { return ('\n' + back.text + '\n').indexOf('\n' + p.text + '\n') < 0; });
    if (composerInput.value.indexOf(back.text) < 0) {
      composerInput.value = back.text + (composerInput.value ? '\n' + composerInput.value : '');
      autoGrow();
    }
  }

  function forgetNote(key) {
    state.localNotes = state.localNotes.filter(function (n) { return n.key !== key; });
  }

  // note says one line at the end of the chat, in place of the last of its kind.
  function note(key, text) {
    forgetNote(key);
    state.localNotes.push({ key: key, text: text });
    if (state.screen === 'session') { refreshSessionUI(); scrollToBottom(); }
  }

  function sendMessage() {
    var text = composerInput.value.trim();
    var pic = picture;
    if ((!text && !pic) || composerInput.disabled) return;
    stopMic();
    picture = null;
    pictureChip.hidden = true;
    commandList.hidden = true;
    var pend = { id: state.nextPendingId++, text: text || ('[' + pic.name + ']'), picture: !!pic, accepted: false };
    pend.before = saidBefore(pend);
    state.pending.push(pend);
    composerInput.value = '';
    autoGrow();
    refreshSessionUI();
    scrollToBottom();
    var body = { session: currentSession(), text: text };
    if (pic) { body.image = pic.data; body.name = pic.name; }
    fetchJSON('POST', '/api/message', body, pic ? 60000 : 12000).then(function (res) {
      if (res.status === 200 && res.data && res.data.ok) {
        pend.accepted = true;
        forgetNote('not-sent');
        forgetNote('picture');
        // The server carries it from here; the next snapshot shows its block.
        window.setTimeout(function () {
          var idx = state.pending.indexOf(pend);
          if (idx >= 0) {
            state.pending.splice(idx, 1);
            if (state.screen === 'session') { refreshSessionUI(); scrollToBottom(); }
          }
        }, text.charAt(0) === '/' ? 1500 : 10000); // a command has no block of its own
        if (state.screen === 'session') renderTranscript(state.snapshot);
        return;
      }
      // Nothing written here is lost: it goes back in the box to send again.
      var at = state.pending.indexOf(pend);
      if (at >= 0) state.pending.splice(at, 1);
      if (text) composerInput.value = text + (composerInput.value ? '\n' + composerInput.value : '');
      if (pic && !picture) { picture = pic; pictureChip.hidden = false; }
      else if (pic) note('picture', COPY.pictureLost);
      autoGrow();
      if (res.status === 401) {
        state.everPaired = true;
        goPair(true);
        return;
      }
      note('not-sent', COPY.messageBack);
    });
  }

  // ---------- Ask sheets (S3/S4/S5) ----------
  // A screen is what the terminal shows beside the chat: a list, the model
  // picker, a connect step, the side chat, the plan card, an info card.
  var SCREEN_KINDS = { menu: 1, picker: 1, connect: 1, side: 1, plan: 1, info: 1 };
  function kindOf(ask) {
    if (!ask) return null;
    if (ask.kind === 'question') return 'question';
    if (ask.kind === 'secret') return 'secret';
    if (SCREEN_KINDS[ask.kind]) return 'screen';
    return 'approve';
  }

  function askKeyOf(ask) {
    if (!ask) return '';
    return ask.id || (ask.kind + ':' + ask.title + ':' + ask.question);
  }

  // askContentOf fingerprints the card's content, so a re-sent ask under the
  // same id whose content changed (a session/always option added, a body or
  // where line changed) is rebuilt instead of keeping the first drawing.
  function askContentOf(ask) {
    if (!ask) return '';
    try {
      return JSON.stringify([
        ask.kind, ask.title, ask.question, ask.prompt, ask.body || null, ask.where || null,
        ask.tag || '', !!ask.irreversible, ask.highlighted || '', ask.options || [],
        ask.secret || '', ask.tool || '', ask.text || '', ask.rows || null,
        ask.field || null, ask.index || 0
      ]);
    } catch (e) {
      return '';
    }
  }

  function clearSheetNotice() {
    if (state.askNoticeTimer) { clearTimeout(state.askNoticeTimer); state.askNoticeTimer = null; }
    if (sheetHost) {
      var stale = sheetHost.querySelector('.sheet--notice');
      if (stale) stale.parentNode.removeChild(stale);
    }
  }

  function closeSheet() {
    state.ask = null;
    state.askMode = null;
    state.askKey = null;
    state.askSend = false;
    state.askGoneReason = null;
    if (sheetHost) {
      sheetHost.hidden = true;
      sheetHost.innerHTML = '';
    }
  }

  function setSheetStatus(text, cls) {
    var el = sheetHost.querySelector('[data-status]');
    if (!el) return;
    if (!text) { el.hidden = true; el.textContent = ''; return; }
    el.textContent = text;
    el.className = 'sheet__status' + (cls ? ' ' + cls : '');
    el.hidden = false;
  }

  // showSheetNotice replaces the sheet with a small box holding one line for
  // one second (used for "Answered at the terminal").
  function showSheetNotice(text) {
    clearSheetNotice();
    sheetHost.innerHTML = '';
    sheetHost.hidden = false;
    var box = makeEl('div', 'sheet sheet--notice');
    box.setAttribute('role', 'status');
    box.setAttribute('aria-live', 'polite');
    box.appendChild(makeEl('div', 'sheet__status sheet__status--ok', text));
    sheetHost.appendChild(box);
    state.askNoticeTimer = setTimeout(function () {
      state.askNoticeTimer = null;
      var el = sheetHost.querySelector('.sheet--notice');
      if (el) {
        sheetHost.hidden = true;
        sheetHost.innerHTML = '';
      }
    }, 1000);
  }

  function showAnsweredHere(ask, label) {
    var key = askKeyOf(ask);
    state.askAnswered[key] = label || '';
    state.askLocalAnswerAt = Date.now();
    state.localNotes.push({ key: key, text: COPY.answeredPhone + (label || '') });
    closeSheet();
    clearSheetNotice();
    if (state.screen === 'session') { renderTranscript(state.snapshot); scrollToBottom(); }
  }

  function chipText() {
    return (state.snapshot && state.snapshot.project) ? state.snapshot.project : 'Mr. Code';
  }

  // renderAskSheet keeps the bottom sheet in step with snapshot.ask.
  function renderAskSheet(snap) {
    if (state.screen !== 'session') return;
    var ask = snap && snap.ask;

    if (!ask) {
      // The ask is gone from the snapshot.
      if (state.ask) {
        if (state.askMode === 'screen') {
          closeSheet(); // the terminal closed it, or the answer moved on
        } else if (state.askMode === 'secret') {
          closeSheet(); // terminal answered a secret: close quietly
        } else if (state.askGoneReason === 'already') {
          closeSheet();
        } else if (state.askGoneReason === 'answered') {
          closeSheet();
        } else {
          // Answered at the terminal: show it for one second, then close.
          closeSheet();
          clearSheetNotice();
          showSheetNotice(COPY.answeredTerminal);
        }
      }
      return;
    }

    var mode = kindOf(ask);
    var key = askKeyOf(ask);

    // Secret dismissed locally with OK stays dismissed for this ask only.
    if (mode === 'secret' && state.askDismissed[key]) {
      if (state.askMode === 'secret') closeSheet();
      return;
    }
    // Already answered from this phone: a stale snapshot must not bring the
    // card back while the daemon finishes clearing it.
    if (state.askAnswered[key] !== undefined) {
      if (state.ask && state.askKey === key) closeSheet();
      return;
    }

    // Same ask already built with the same content: only refresh
    // status/lock state. If the card's content changed, fall through and
    // rebuild it.
    if (state.ask && state.askKey === key && state.askMode === mode && state.askContent === askContentOf(ask)) {
      if (mode === 'approve' && !state.askSend) updateApproveLock(ask);
      return;
    }

    clearSheetNotice();
    state.ask = ask;
    state.askMode = mode;
    state.askKey = key;
    state.askContent = askContentOf(ask);
    state.askSend = false;
    state.askGoneReason = null;

    if (mode === 'approve') buildApproveSheet(ask);
    else if (mode === 'question') buildQuestionSheet(ask);
    else if (mode === 'screen') { buildScreenSheet(ask); return; }
    else buildSecretSheet(ask);
  }

  // optionButton builds one option button: the label span, and for the
  // highlighted (default) choice an 18px radio mark plus a small "default"
  // word — both outside the label's text node, with aria-current="true".
  // When num is given (S4 question), a muted Geist Mono number span ("1.")
  // sits first, beside the label and never inside its text node.
  function optionButton(opt, highlighted, extraClass, onChoose, num) {
    var label = opt && opt.label ? opt.label : String(opt && opt.value || '');
    var value = opt && opt.value !== undefined ? opt.value : label;
    var btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'opt-btn' + (num ? ' opt-btn--numbered' : '') + (extraClass ? ' ' + extraClass : '');
    btn.setAttribute('data-value', value);
    btn.setAttribute('data-label', label);
    if (num) {
      var numEl = makeEl('span', 'opt-num', num);
      numEl.setAttribute('aria-hidden', 'true');
      btn.appendChild(numEl);
    }
    var isMarked = !!(highlighted && (highlighted === value || highlighted === label));
    if (isMarked) {
      btn.classList.add('opt-btn--marked');
      btn.setAttribute('aria-current', 'true');
      var radio = makeEl('span', 'opt-btn__radio', '');
      radio.setAttribute('aria-hidden', 'true');
      btn.appendChild(radio);
    }
    btn.appendChild(makeEl('span', 'opt-btn__label', label));
    if (isMarked) btn.appendChild(makeEl('span', 'opt-btn__default', COPY.defaultWord));
    btn.addEventListener('click', function () { onChoose(value, label, btn); });
    return btn;
  }

  function defaultOptionLabel(options, highlighted) {
    var i;
    if (highlighted) {
      for (i = 0; i < options.length; i++) {
        var o = options[i] || {};
        var l = o.label || String(o.value || '');
        if (highlighted === o.value || highlighted === l) return l;
      }
    }
    for (i = 0; i < options.length; i++) {
      if (options[i] && options[i].value === 'allow') return options[i].label || 'Yes, once';
    }
    return options.length ? (options[0].label || String(options[0].value || '')) : '';
  }

  // BODY_KINDS are the line kinds Mr. Code's approvalCard sends: command
  // ($ …), path (✎ …), add (+…), del (-…), hunk (@@…) and text. Anything
  // else renders as plain text.
  var BODY_KINDS = { command: 1, path: 1, add: 1, del: 1, hunk: 1, text: 1 };

  // renderBody fills the ink block with the terminal's cleaned body lines,
  // one span per line so each kind gets its colour. A card from an older
  // bridge (no body) falls back to the raw prompt, line by line.
  function renderBody(promptEl, ask) {
    var lines = [];
    if (Array.isArray(ask.body) && ask.body.length) {
      lines = ask.body.map(function (item) {
        var kind = item && BODY_KINDS[item.kind] ? item.kind : 'text';
        return { kind: kind, text: item && item.text !== undefined && item.text !== null ? String(item.text) : '' };
      });
    } else {
      lines = String(ask.prompt || '').split('\n').map(function (text) {
        return { kind: 'text', text: text };
      });
    }
    promptEl.textContent = '';
    lines.forEach(function (line) {
      // Each span is display:block with white-space:pre, so it takes exactly
      // one line (no newline text nodes, which would double-space the pre).
      var span = document.createElement('span');
      span.className = 'body-line body-line--' + line.kind;
      span.textContent = line.text;
      promptEl.appendChild(span);
    });
  }

  // answerBody is what an answer sends: the choice, and the owner's words
  // beside it when they wrote any.
  function answerBody(ask, value, words) {
    var body = { session: currentSession(), id: ask.id, value: value };
    words = String(words || '').trim();
    if (words) body.text = words;
    return body;
  }

  function buildApproveSheet(ask) {
    var node = tplApprove.content.cloneNode(true);
    var wordsEl = node.querySelector('[data-words]');
    if (ask.field) {
      wordsEl.placeholder = ask.field.placeholder || '';
      wordsEl.setAttribute('data-key', askKeyOf(ask));
      wordsEl.hidden = false;
      // The same card drawn again keeps what is being written.
      var before = sheetHost.querySelector('[data-words]');
      if (before && before.getAttribute('data-key') === askKeyOf(ask)) wordsEl.value = before.value;
    }
    var title = ask.title || 'Approve a step';
    var question = ask.question || 'Go ahead?';
    node.querySelector('[data-chip]').textContent = chipText();
    node.querySelector('[data-title]').textContent = title;
    node.querySelector('[data-question]').textContent = question;
    var promptEl = node.querySelector('[data-body]');
    renderBody(promptEl, ask);

    var irreversible = !!ask.irreversible;
    if (irreversible) promptEl.classList.add('prompt-block--danger');

    // The where line: the terminal's own words joined by " · ".
    var whereEl = node.querySelector('[data-where]');
    var where = Array.isArray(ask.where) ? ask.where.filter(Boolean) : [];
    whereEl.textContent = where.join(' · ');
    whereEl.hidden = where.length === 0;

    // The tag is the terminal's plain words: can be undone / only reads in
    // green, ⚠ cannot be undone in red (an irreversible step is always red).
    var tagEl = node.querySelector('[data-tag]');
    var tagWords = typeof ask.tag === 'string' ? ask.tag : '';
    if (irreversible || tagWords === '⚠ cannot be undone') {
      tagEl.textContent = '⚠ cannot be undone';
      tagEl.className = 'tag tag--red';
      tagEl.hidden = false;
    } else if (tagWords === 'can be undone' || tagWords === 'only reads') {
      tagEl.textContent = tagWords;
      tagEl.className = 'tag tag--green';
      tagEl.hidden = false;
    } else {
      tagEl.hidden = true;
    }
    node.querySelector('[data-irreversible-note]').hidden = !irreversible;

    var options = Array.isArray(ask.options) ? ask.options.slice() : [];
    if (!options.length) {
      // The daemon always sends the terminal's own labels; these two are the
      // approval words from Mr. Code's labels map, kept as a last resort so
      // the card is never empty.
      options = [
        { label: 'Yes, once', value: 'allow' },
        { label: 'No, and tell Mr. Code what to do instead', value: 'decline' }
      ];
    }
    var highlighted = ask.highlighted || '';
    var optsWrap = node.querySelector('[data-options]');

    options.forEach(function (opt) {
      var value = opt && opt.value !== undefined ? opt.value : (opt && opt.label) || '';
      var extra = '';
      if (value === 'decline') {
        // Irreversible: the No button is the filled one, in solid ink (a
        // firm stop, never a red siren). A reversible decline stays quiet.
        if (irreversible) extra = 'opt-btn--ink';
      } else if (value === 'allow' && !irreversible) {
        extra = 'opt-btn--primary';
      }
      optsWrap.appendChild(optionButton(opt, highlighted, extra, function (v, l, btn) {
        sendApprove(ask, v, l, btn);
      }));
    });

    node.querySelector('[data-terminal]').textContent = COPY.terminalNote;

    // The screen-reader summary heard before the buttons.
    var defLabel = defaultOptionLabel(options, highlighted);
    var summary = title + '. ' + question;
    if (defLabel) summary += ' ' + COPY.summaryDefault + defLabel + '.';
    if (irreversible) summary += COPY.summaryWarning;
    else if (tagWords === 'can be undone') summary += COPY.summaryUndo;
    node.querySelector('#sr-approve').textContent = summary;

    clearSheetNotice();
    sheetHost.hidden = false;
    sheetHost.innerHTML = '';
    sheetHost.appendChild(node);
    wireToggle(ask);

    updateApproveLock(ask);
  }

  // wireToggle lets the owner fold a card down to its head line to read the
  // chat behind it, and open it again; the choice holds for that card.
  function wireToggle(ask) {
    var key = askKeyOf(ask);
    var sheet = sheetHost.querySelector('.sheet');
    var btn = sheetHost.querySelector('[data-toggle]');
    if (!sheet || !btn) return;
    function apply() {
      var folded = !!state.askCollapsed[key];
      sheet.classList.toggle('sheet--folded', folded);
      btn.textContent = folded ? COPY.show : COPY.hide;
      btn.setAttribute('aria-expanded', folded ? 'false' : 'true');
    }
    btn.addEventListener('click', function (e) {
      e.stopPropagation();
      state.askCollapsed[key] = !state.askCollapsed[key];
      apply();
    });
    var head = sheet.querySelector('.sheet__head');
    if (head) head.addEventListener('click', function () {
      if (state.askCollapsed[key]) { state.askCollapsed[key] = false; apply(); }
    });
    apply();
  }

  function updateApproveLock(ask) {
    var locked = state.askSend;
    sheetHost.querySelectorAll('.opt-btn').forEach(function (b) { b.disabled = locked; });
  }

  function sendApprove(ask, value, label, btn) {
    if (state.askSend) return;
    state.askSend = true;
    sheetHost.querySelectorAll('.opt-btn').forEach(function (b) { b.disabled = true; });
    var lbl = btn.querySelector('.opt-btn__label');
    var old = lbl ? lbl.textContent : label;
    if (lbl) lbl.textContent = COPY.sending;
    setSheetStatus(COPY.sending, '');
    var wordsEl = sheetHost.querySelector('[data-words]');
    fetchJSON('POST', '/api/answer', answerBody(ask, value, wordsEl && wordsEl.value), 12000).then(function (res) {
      state.askSend = false;
      if (res.status === 200 && res.data && res.data.ok) {
        state.askGoneReason = 'answered';
        showAnsweredHere(ask, label);
        return;
      }
      if (lbl) lbl.textContent = old;
      if (res.status === 401) {
        state.everPaired = true;
        goPair(true);
        return;
      }
      var err = res.data && res.data.error;
      if (err === 'already_answered') {
        state.askGoneReason = 'already';
        state.askSend = true; // keep locked
        setSheetStatus(COPY.alreadyAnswered, 'sheet__status--red');
        return;
      }
      setSheetStatus(COPY.couldntSend, 'sheet__status--red');
      // Still waiting: unlock so the owner can try again.
      updateApproveLock(ask);
    });
  }

  function buildQuestionSheet(ask) {
    var node = tplQuestion.content.cloneNode(true);
    var question = ask.question || '';
    node.querySelector('[data-chip]').textContent = chipText();
    node.querySelector('[data-question]').textContent = question;
    var options = Array.isArray(ask.options) ? ask.options : [];
    var optsWrap = node.querySelector('[data-options]');
    var highlighted = ask.highlighted || '';

    options.forEach(function (opt, i) {
      optsWrap.appendChild(optionButton(opt, highlighted, '', function (v) {
        sendQuestion(ask, v);
      }, (i + 1) + '.'));
    });

    // The screen-reader summary: the question, the options in order, the default.
    var labels = options.map(function (o) {
      return (o && (o.label || String(o.value || ''))) || '';
    }).filter(function (l) { return l; });
    var summary = question;
    if (labels.length) summary += ' Options: ' + labels.join(', ') + '.';
    var defLabel = defaultOptionLabel(options, highlighted);
    if (defLabel) summary += ' ' + COPY.summaryDefault + defLabel + '.';
    node.querySelector('#sr-question').textContent = summary;

    clearSheetNotice();
    sheetHost.hidden = false;
    sheetHost.innerHTML = '';
    sheetHost.appendChild(node);

    var input = sheetHost.querySelector('[data-answer-input]');
    var sendBtn = sheetHost.querySelector('[data-send-answer]');
    input.placeholder = COPY.orType;
    sendBtn.textContent = COPY.sendAnswer;
    if (!options.length) {
      // No choices: the text field alone.
      var wrap = sheetHost.querySelector('[data-options]');
      if (wrap) wrap.hidden = true;
    }
    sendBtn.addEventListener('click', function () {
      var typed = (input.value || '').trim();
      sendQuestion(ask, typed);
    });
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.isComposing) {
        e.preventDefault();
        sendQuestion(ask, (input.value || '').trim());
      }
    });
    sheetHost.querySelector('[data-terminal]').textContent = COPY.terminalNote;
    wireToggle(ask);

  }

  function lockQuestion(ask) {
    var locked = state.askSend;
    sheetHost.querySelectorAll('.opt-btn').forEach(function (b) { b.disabled = locked; });
    var input = sheetHost.querySelector('[data-answer-input]');
    if (input) input.disabled = locked;
    var sendBtn = sheetHost.querySelector('[data-send-answer]');
    if (sendBtn) sendBtn.disabled = locked;
  }

  function sendQuestion(ask, value) {
    if (state.askSend) return;
    value = String(value || '').trim();
    if (!value) {
      setSheetStatus(COPY.orType, '');
      return;
    }
    state.askSend = true;
    lockQuestion(ask);
    setSheetStatus(COPY.sending, '');
    // The daemon needs a non-empty value; the bridge takes the value as the
    // answer text (option text, or the words typed).
    fetchJSON('POST', '/api/answer', { session: currentSession(), id: ask.id, value: value }, 12000).then(function (res) {
      if (res.status === 200 && res.data && res.data.ok) {
        state.askGoneReason = 'answered';
        var sentLabel = value;
        for (var oi = 0; oi < (ask.options || []).length; oi++) {
          var o = ask.options[oi];
          if (o && (o.value === value || o.label === value)) { sentLabel = o.label || value; break; }
        }
        showAnsweredHere(ask, sentLabel);
        return;
      }
      state.askSend = false;
      if (res.status === 401) {
        state.everPaired = true;
        goPair(true);
        return;
      }
      var err = res.data && res.data.error;
      if (err === 'already_answered') {
        state.askGoneReason = 'already';
        state.askSend = true;
        lockQuestion(ask);
        setSheetStatus(COPY.alreadyAnswered, 'sheet__status--red');
        return;
      }
      setSheetStatus(COPY.couldntSend, 'sheet__status--red');
      lockQuestion(ask);
    });
  }

  // buildScreenSheet draws a screen: its title, words, a box to type in, the
  // rows to tap and its buttons. A tap or typed words go to Mr. Code as the
  // terminal's keys would; the card then comes back as it stands.
  // factsTable draws Status, Usage or State: a quiet label beside its value,
  // each piece of the value in its meaning colour.
  function factsTable(rows) {
    var dl = makeEl('dl', 'facts-table');
    rows.forEach(function (row) {
      if (!row || !row.label) return;
      dl.appendChild(makeEl('dt', 'facts-table__label', row.label));
      var dd = makeEl('dd', 'facts-table__value');
      (Array.isArray(row.value) ? row.value : []).forEach(function (segs) {
        var line = makeEl('div', 'facts-table__line');
        (Array.isArray(segs) ? segs : []).forEach(function (sg) {
          if (!sg || !sg.t) return;
          var cls = (sg.r ? 'mc-r-' + sg.r : '') + (sg.b ? ' mc-b' : '') + (/[\u2580-\u259F]/.test(sg.t) ? ' facts-table__meter' : '');
          line.appendChild(makeEl('span', cls, sg.t));
        });
        dd.appendChild(line);
      });
      dl.appendChild(dd);
    });
    return dl;
  }

  // TONES are the meanings a fact's colour can have.
  var TONES = { ok: 1, warn: 1, bad: 1, accent: 1 };
  function toneOf(f) { return f && TONES[f.tone] ? f.tone : 'plain'; }

  // renderFacts draws what Mr. Code's header and footer say: the state of
  // the work under the project's name, model, context and cost above the
  // message box. Same facts and meanings as the terminal, the app's look.
  function renderFacts(f) {
    var perm = f && f.permission;
    permBadge.hidden = !perm;
    permBadge.textContent = perm || '';

    var now = f && (f.activity || f.connection);
    activityEl.hidden = !(now && now.text);
    if (now && now.text) {
      activityEl.className = 'activity activity--' + toneOf(now);
      activityText.textContent = now.text;
      activityClock.setAttribute('data-since', now.since ? String(now.since) : '');
    } else {
      activityClock.setAttribute('data-since', '');
    }
    tickClock();

    mcNotice.hidden = !(f && f.notice && f.notice.text);
    if (!mcNotice.hidden) {
      mcNotice.className = 'mc-notice mc-notice--' + toneOf(f.notice);
      mcNotice.textContent = f.notice.text;
    }

    mcChips.innerHTML = '';
    if (f) {
      var chip = function (label, value, tone, cls, command) {
        var c = makeEl(command ? 'button' : 'span', 'mc-chip mc-chip--' + (tone || 'plain') + (cls ? ' ' + cls : ''));
        if (command) { c.type = 'button'; c.setAttribute('data-command', command); }
        if (label) c.appendChild(makeEl('span', 'mc-chip__label', label));
        c.appendChild(makeEl('span', 'mc-chip__value', value));
        mcChips.appendChild(c);
      };
      if (f.model) chip(f.backup ? 'Backup' : '', f.model, f.backup ? 'warn' : '', 'mc-chip--model');
      if (f.context && f.context.text) chip('Context', f.context.text, toneOf(f.context));
      if (f.cost && f.cost.text) chip(f.cost.est ? 'About' : 'Spent', f.cost.text, toneOf(f.cost));
      if (f.planLocked) chip('', 'Plan approved', 'accent');
      if (f.branch) chip('Branch', f.branch);
      (Array.isArray(f.links) ? f.links : []).forEach(function (l) {
        if (l && l.text) chip('', l.text, 'accent', 'mc-chip--link', l.command);
      });
    }
    mcChips.hidden = !mcChips.firstChild;
    markChipsMore();
  }

  // markChipsMore fades the chips' right edge while more of them are out of
  // sight, so it is clear they scroll.
  function markChipsMore() {
    var more = mcChips.scrollWidth - mcChips.clientWidth - mcChips.scrollLeft > 4;
    mcChips.classList.toggle('mc-chips--more', more);
  }
  mcChips.addEventListener('scroll', markChipsMore, { passive: true });

  // tickClock counts the work's clock on the phone, from when it started,
  // so the window does not send a new header every second.
  var clockTimer = 0;
  function tickClock() {
    var since = Number(activityClock.getAttribute('data-since')) || 0;
    if (!since || activityEl.hidden) {
      activityClock.textContent = '';
      if (clockTimer) { clearInterval(clockTimer); clockTimer = 0; }
      return;
    }
    var s = Math.max(0, Math.floor((Date.now() - since) / 1000));
    var h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60, sec = s % 60;
    activityClock.textContent = (h ? h + ':' + (m < 10 ? '0' : '') : '') + m + ':' + (sec < 10 ? '0' : '') + sec;
    if (!clockTimer) clockTimer = setInterval(tickClock, 1000);
  }

  var STATE_MARK = { connected: '\u25CF', on: '\u25CF', installed: '\u25C6', available: '\u25CB', off: '\u25CB' };

  function buildScreenSheet(ask) {
    var key = askKeyOf(ask);
    var prev = sheetHost.querySelector('.sheet--screen');
    var keep = null;
    if (prev && prev.getAttribute('data-key') === key) {
      var pf = prev.querySelector('[data-field]');
      var pl = prev.querySelector('.screen__rows');
      var pt = prev.querySelector('.screen__text, .screen__mono');
      keep = {
        focused: !!pf && document.activeElement === pf,
        value: pf ? pf.value : null,
        caret: pf && pf.type !== 'password' ? pf.selectionStart : null,
        rows: pl ? pl.scrollTop : 0,
        text: pt ? pt.scrollTop : 0
      };
    }
    clearSheetNotice();
    sheetHost.innerHTML = '';
    sheetHost.hidden = false;

    var sheet = makeEl('div', 'sheet sheet--screen sheet--' + ask.kind);
    sheet.setAttribute('data-key', key);
    // The same card with newer words does not open again: it would flash.
    if (keep) sheet.style.animation = 'none';
    sheet.setAttribute('role', 'dialog');
    sheet.setAttribute('aria-modal', 'false');
    sheet.appendChild(makeEl('div', 'grab'));
    var head = makeEl('div', 'sheet__head');
    var heading = makeEl('div', 'sheet__heading', ask.title || 'Mr. Code');
    heading.id = 'screen-heading';
    sheet.setAttribute('aria-labelledby', heading.id);
    head.appendChild(heading);
    var toggle = makeEl('button', 'sheet__toggle', COPY.hide);
    toggle.type = 'button';
    toggle.setAttribute('data-toggle', '');
    toggle.setAttribute('aria-expanded', 'true');
    head.appendChild(toggle);
    sheet.appendChild(head);

    if (ask.question) sheet.appendChild(makeEl('div', 'sheet__question', ask.question));
    if (ask.prompt) sheet.appendChild(makeEl('div', 'screen__prompt', ask.prompt));
    var textEl = null;
    if (ask.text) {
      if (Array.isArray(ask.table) && ask.table.length) {
        textEl = factsTable(ask.table);
      } else if (ask.mono) {
        textEl = makeEl('pre', 'screen__mono', ask.text);
      } else {
        textEl = markdownEl(ask.text);
        textEl.className += ' screen__text';
      }
      // The plan's choices come first, in reach; its words follow below.
      if (ask.kind !== 'plan') sheet.appendChild(textEl);
    }

    var field = null;
    if (ask.field) {
      var box = makeEl('div', 'screen__field');
      field = makeEl('input', 'answer-input');
      field.type = ask.field.secret ? 'password' : 'text';
      field.placeholder = ask.field.placeholder || '';
      field.setAttribute('aria-label', ask.field.placeholder || ask.title || 'Type here');
      field.setAttribute('data-field', '');
      field.autocomplete = 'off';
      field.setAttribute('autocapitalize', 'off');
      field.setAttribute('autocorrect', 'off');
      field.spellcheck = false;
      field.setAttribute('enterkeyhint', 'send');
      field.value = keep && keep.value !== null ? keep.value : (ask.field.value || '');
      var go = makeEl('button', 'btn btn--primary screen__send', ask.field.send || 'Send');
      go.type = 'button';
      var submit = function () {
        var v = field.value;
        if (ask.field.secret) field.value = '';
        sendScreen(ask, 'text:' + v, undefined, function () { if (ask.field.secret && !field.value) field.value = v; });
      };
      go.addEventListener('click', submit);
      field.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' && !e.isComposing) {
          e.preventDefault();
          if (ask.kind === 'plan') field.blur(); else submit();
        }
      });
      if (ask.field.live && !ask.field.secret) {
        var timer = null;
        field.addEventListener('input', function () {
          if (timer) clearTimeout(timer);
          timer = setTimeout(function () { sendLive(ask, 'text:' + field.value); }, 350);
        });
      }
      box.appendChild(field);
      // A plan's words go with the choice tapped below them.
      if (ask.kind !== 'plan') box.appendChild(go);
      sheet.appendChild(box);
    }

    var rows = Array.isArray(ask.rows) ? ask.rows : [];
    if (rows.length) {
      var list = makeEl('div', 'screen__rows');
      var group = null;
      rows.forEach(function (row, i) {
        if (row.group && row.group !== group) {
          list.appendChild(makeEl('div', 'screen__group', row.group));
          group = row.group;
        }
        var btn = makeEl('button', 'screen__row' + (row.current ? ' screen__row--current' : '') + (i === ask.index ? ' screen__row--at' : ''));
        btn.type = 'button';
        if (row.state) {
          var mark = makeEl('span', 'screen__dot screen__dot--' + row.state, STATE_MARK[row.state] || '\u25CB');
          mark.setAttribute('aria-hidden', 'true');
          btn.appendChild(mark);
        }
        var words = makeEl('span', 'screen__words');
        words.appendChild(makeEl('span', 'screen__label', row.label));
        if (row.detail) words.appendChild(makeEl('span', 'screen__detail', row.detail));
        btn.appendChild(words);
        if (row.state) btn.appendChild(makeEl('span', 'screen__state screen__state--' + row.state, row.state));
        if (row.current) btn.appendChild(makeEl('span', 'screen__mark', '\u2713'));
        btn.addEventListener('click', function () {
          btn.classList.add('screen__row--sent');
          sendScreen(ask, 'pick:' + i + ':' + row.label, ask.kind === 'plan' && field ? field.value : '');
        });
        list.appendChild(btn);
      });
      sheet.appendChild(list);
    } else if (ask.kind === 'picker' || ask.kind === 'menu') {
      sheet.appendChild(makeEl('div', 'screen__prompt', COPY.nothingMatches));
    }

    if (textEl && ask.kind === 'plan') sheet.appendChild(textEl);

    var opts = Array.isArray(ask.options) ? ask.options : [];
    if (opts.length) {
      var bar = makeEl('div', 'screen__buttons');
      opts.forEach(function (o) {
        var b = makeEl('button', 'screen__btn' + (o.value === ask.highlighted ? ' screen__btn--on' : ''), o.label);
        b.type = 'button';
        b.addEventListener('click', function () { sendScreen(ask, o.value); });
        bar.appendChild(b);
      });
      sheet.appendChild(bar);
    }
    var status = makeEl('div', 'sheet__status');
    status.setAttribute('data-status', '');
    status.setAttribute('role', 'status');
    status.hidden = true;
    sheet.appendChild(status);

    sheetHost.appendChild(sheet);
    wireToggle(ask);
    if (keep) {
      var nl = sheet.querySelector('.screen__rows');
      if (nl) nl.scrollTop = keep.rows;
      var nt = sheet.querySelector('.screen__text, .screen__mono');
      if (nt) nt.scrollTop = keep.text;
      if (field && keep.focused) {
        field.focus();
        if (keep.caret !== null) { try { field.setSelectionRange(keep.caret, keep.caret); } catch (e) {} }
      }
    }
  }

  // One tap at a time: a second one while the first is on its way is the same tap.
  function sendScreen(ask, value, words, failed) {
    if (state.screenBusy) return;
    state.screenBusy = true;
    postScreen(ask, value, words, function (ok) {
      state.screenBusy = false;
      if (!ok && failed) failed();
    });
  }

  // What is typed goes one after the other, the newest last.
  function sendLive(ask, value) {
    if (state.liveBusy) { state.liveNext = [ask, value]; return; }
    state.liveBusy = true;
    postScreen(ask, value, undefined, function () {
      var next = state.liveNext;
      state.liveBusy = false;
      state.liveNext = null;
      if (next) sendLive(next[0], next[1]);
    });
  }

  function postScreen(ask, value, words, done) {
    setSheetStatus('', '');
    fetchJSON('POST', '/api/answer', answerBody(ask, value, words), 12000).then(function (res) {
      done(res.status === 200);
      if (res.status === 200) return;
      sheetHost.querySelectorAll('.screen__row--sent').forEach(function (b) { b.classList.remove('screen__row--sent'); });
      if (res.status === 401) { state.everPaired = true; goPair(true); return; }
      var gone = res.data && res.data.error === 'already_answered';
      setSheetStatus(gone ? COPY.closedThere : COPY.notSent, 'sheet__status--red');
    });
  }

  function buildSecretSheet(ask) {
    var node = tplSecret.content.cloneNode(true);
    node.querySelector('[data-chip]').textContent = chipText();
    var keyName = (ask.secret === undefined || ask.secret === null) ? '' : String(ask.secret);
    node.querySelector('[data-secret-name]').textContent = keyName;
    var promptEl = node.querySelector('[data-prompt]');
    if (ask.prompt) {
      promptEl.textContent = ask.prompt;
      promptEl.hidden = false;
    } else {
      promptEl.hidden = true;
    }
    // The screen-reader summary: the key being asked for and the terminal's own note.
    node.querySelector('#sr-secret').textContent =
      COPY.secretTitlePrefix + keyName + '. ' + COPY.secretNote + ' ' + COPY.secretType;

    clearSheetNotice();
    sheetHost.hidden = false;
    sheetHost.innerHTML = '';
    sheetHost.appendChild(node);

    var input = sheetHost.querySelector('[data-answer-input]');
    var sendBtn = sheetHost.querySelector('[data-send-answer]');
    input.placeholder = COPY.pasteKey;
    sendBtn.textContent = COPY.useKey;
    // A window from before keys could be given here takes it only at the terminal.
    var phoneKey = !!ask.phoneKey;
    input.hidden = !phoneKey;
    sendBtn.hidden = !phoneKey;
    sheetHost.querySelector('[data-terminal]').textContent = phoneKey ? COPY.secretType : COPY.terminalOnly;
    sendBtn.addEventListener('click', function () { sendSecret(ask, input); });
    input.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); sendSecret(ask, input); }
    });
    wireToggle(ask);

  }

  // sendSecret hands the key to the Mr. Code window and forgets it here: once
  // it is taken, only "key given" is noted on the phone.
  function sendSecret(ask, input) {
    if (state.askSend) return;
    var value = String(input.value || '').trim();
    if (!value) { setSheetStatus(COPY.pasteKey, ''); return; }
    input.value = '';
    state.askSend = true;
    lockQuestion(ask);
    setSheetStatus(COPY.sending, '');
    fetchJSON('POST', '/api/answer', { session: currentSession(), id: ask.id, value: value }, 12000).then(function (res) {
      if (res.status === 200 && res.data && res.data.ok) {
        value = '';
        state.askGoneReason = 'answered';
        showAnsweredHere(ask, (ask.secret ? ask.secret + ' ' : '') + COPY.keyGiven);
        return;
      }
      state.askSend = false;
      if (res.status === 401) { state.everPaired = true; goPair(true); return; }
      if (res.data && res.data.error === 'already_answered') {
        state.askGoneReason = 'already';
        state.askSend = true;
        lockQuestion(ask);
        setSheetStatus(COPY.alreadyAnswered, 'sheet__status--red');
        return;
      }
      input.value = value; // to send again
      setSheetStatus(COPY.couldntSend, 'sheet__status--red');
      lockQuestion(ask);
    });
  }

  // ---------- WebSocket and connection lifecycle ----------
  var RECONNECT_DELAYS = [1000, 2000, 4000, 8000, 10000];

  function stopConnection() {
    state.connecting = false;
    if (state.retryTimer) { clearTimeout(state.retryTimer); state.retryTimer = null; }
    stopHeartbeat();
    if (state.ws) {
      var ws = state.ws;
      state.ws = null;
      ws.onopen = ws.onclose = ws.onerror = ws.onmessage = null;
      try { ws.close(); } catch (e) {}
    }
    state.wsOpen = false;
  }

  function connect() {
    if (state.retryTimer) { clearTimeout(state.retryTimer); state.retryTimer = null; }
    stopWsOnly();
    if (!state.wsEverOpened) {
      state.connecting = true;
      if (state.screen === 'session') refreshSessionUI();
    }

    var proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    var url = proto + '//' + window.location.host + withSel('/ws');
    var ws;
    try {
      ws = new WebSocket(url);
    } catch (e) {
      handleClosed();
      return;
    }
    state.ws = ws;
    state.lastSeen = Date.now();

    ws.onopen = function () {
      if (state.ws !== ws) return;
      state.wsOpen = true;
      state.wsEverOpened = true;
      state.connecting = false;
      state.retryIndex = 0;
      state.lastSeen = Date.now();
      startHeartbeat(ws);
      if (state.screen === 'session') refreshSessionUI();
    };

    ws.onmessage = function (ev) {
      if (state.ws !== ws) return;
      state.lastSeen = Date.now();
      var snap;
      try { snap = JSON.parse(ev.data); } catch (e) { return; }
      if (snap && snap.type === 'beat') return; // the link is alive; nothing changed
      applySnapshot(snap);
    };

    ws.onclose = function () {
      if (state.ws !== ws) return;
      state.ws = null;
      state.wsOpen = false;
      stopHeartbeat();
      handleClosed();
    };

    ws.onerror = function () { /* onclose follows */ };
  }

  function stopWsOnly() {
    stopHeartbeat();
    if (state.ws) {
      var ws = state.ws;
      state.ws = null;
      ws.onopen = ws.onclose = ws.onerror = ws.onmessage = null;
      try { ws.close(); } catch (e) {}
    }
    state.wsOpen = false;
  }

  function startHeartbeat(ws) {
    stopHeartbeat();
    state.lastSeen = Date.now();
    state.deadTimer = setInterval(function () {
      if (state.ws !== ws) { stopHeartbeat(); return; }
      if (Date.now() - state.lastSeen > 30000) {
        // 30 s of silence: treat the link as dead and reconnect.
        stopWsOnly();
        handleClosed();
      }
    }, 5000);
  }

  function stopHeartbeat() {
    if (state.deadTimer) { clearInterval(state.deadTimer); state.deadTimer = null; }
  }

  // handleClosed runs after the socket closed or went silent. A quick probe
  // of /api/session tells an unlink (401: back to S1 with the unlinked line)
  // from a dropped link (retry with backoff, transcript stays readable).
  function handleClosed() {
    if (state.screen === 'ended') {
      // Stay on S6; reconnect quietly so a returning session is noticed.
      scheduleReconnect();
      return;
    }
    if (state.screen !== 'session') return;
    fetchJSON('GET', withSel('/api/session'), null, 5000).then(function (res) {
      if (res.status === 401) {
        state.everPaired = true;
        goPair(true);
        return;
      }
      if (res.status === 200 && res.data && res.data.paired === false) {
        state.everPaired = true;
        goPair(true);
        return;
      }
      if (state.screen === 'session' || state.screen === 'ended') scheduleReconnect();
    });
  }

  function scheduleReconnect() {
    if (state.screen !== 'session' && state.screen !== 'ended') return;
    if (state.retryTimer) return;
    if (state.screen === 'session') state.connecting = false;
    var delay = RECONNECT_DELAYS[Math.min(state.retryIndex, RECONNECT_DELAYS.length - 1)];
    state.retryIndex++;
    if (state.screen === 'session') refreshSessionUI();
    state.retryTimer = setTimeout(function () {
      state.retryTimer = null;
      if (state.screen === 'session' || state.screen === 'ended') connect();
    }, delay);
  }

  function applySnapshot(snap) {
    if (!snap) return;

    if (snap.paired === false) {
      // Unlinked from the terminal.
      state.everPaired = true;
      goPair(true);
      return;
    }
    state.everPaired = true;
    if (snap.sessionId && !state.sel) {
      // The phone had chosen nothing and the server showed the only window:
      // view it from now on, and stay on it when more windows join.
      state.sel = snap.sessionId;
      saveSel(state.sel);
      if (state.wsOpen) { stopWsOnly(); connect(); }
    }
    var prev = state.snapshot;
    if (prev && snap.sessionId !== prev.sessionId) {
      // Another session (or none) is shown now: start its transcript afresh.
      closeSheet();
      state.pending = [];
      state.localNotes = [];
      state.renderedCount = -1;
      transcriptItems.innerHTML = '';
      transcriptItems.removeAttribute('data-rendered');
      prev = null;
    }
    state.snapshot = snap;
    // Once a card is gone, the chat itself says how it was answered.
    var asked = askKeyOf(snap.ask);
    state.localNotes = state.localNotes.filter(function (n) { return n.key === asked || state.askAnswered[n.key] === undefined; });
    takeBack(snap);

    // Pending messages accepted once their text is carried in the snapshot.
    if (snap.blocks && snap.blocks.length) {
      for (var p = 0; p < state.pending.length; p++) {
        var pend = state.pending[p];
        for (var i = snap.blocks.length - 1; i >= 0; i--) {
          var b = snap.blocks[i];
          if (b.kind === 'user' && sameWords(pend, b.body) && saidBefore(pend) > pend.before) {
            pend.accepted = true;
            break;
          }
        }
      }
    }

    var live = !!(snap.linkAlive || sessionsOf(snap).length || snap.project || (snap.blocks && snap.blocks.length) || snap.ask);
    if (live) state.sawLiveSession = true;

    if (state.screen === 'ended') {
      // Mr. Code is back: return to the session.
      if (snap.linkAlive || sessionsOf(snap).length) {
        state.connecting = false;
        openSessionScreen();
      }
      return;
    }

    if (state.screen === 'pair' && snap.paired) {
      // Paired elsewhere (or finished in this tab) and the socket is live.
      openSessionScreen();
    }

    // Mr. Code closed at the terminal (or /remote-control off): the bridge
    // link is gone, the session is cleared. Show S6; the socket stays open
    // so a returning session comes back by itself.
    if (state.screen === 'session' && snap.linkAlive === false && !live) {
      enterEnded();
      return;
    }

    refreshSessionUI();
  }

  // ---------- S6: Mr. Code was closed ----------
  function enterEnded() {
    if (state.screen === 'ended') return;
    closePicker();
    closeSheet();
    clearSheetNotice();
    setNewMessage(false);
    state.snapshot = null;
    state.connecting = false;
    endedStatus.hidden = true;
    endedStatus.textContent = '';
    endedStatus.className = 'ended-status';
    tryAgainBtn.textContent = COPY.tryAgain;
    tryAgainBtn.disabled = false;
    show('ended');
  }

  function foundSession(snap) {
    // A live Mr. Code session is back: open S2 and connect.
    state.snapshot = snap;
    state.connecting = true;
    state.retryIndex = 0;
    if (!state.wsOpen) connect();
    openSessionScreen();
    refreshSessionUI();
  }

  function endedProbe(started) {
    return fetchJSON('GET', withSel('/api/session'), null, 5000).then(function (res) {
      if (res.status === 401) {
        state.endedBusy = false;
        tryAgainBtn.disabled = false;
        state.everPaired = true;
        goPair(true);
        return;
      }
      if (res.status === 0) {
        state.endedBusy = false;
        tryAgainBtn.disabled = false;
        endedStatus.textContent = COPY.endedNoConn;
        endedStatus.className = 'ended-status ended-status--muted';
        return;
      }
      var snap = res.data;
      if (snap && (snap.linkAlive || sessionsOf(snap).length)) {
        state.endedBusy = false;
        tryAgainBtn.disabled = false;
        endedStatus.hidden = true;
        foundSession(snap);
        return;
      }
      if (Date.now() - started < 3000) {
        setTimeout(function () { endedProbe(started); }, Math.min(1000, Math.max(0, 3000 - (Date.now() - started))));
        return;
      }
      state.endedBusy = false;
      tryAgainBtn.disabled = false;
      endedStatus.textContent = COPY.stillClosed;
      endedStatus.className = 'ended-status';
    });
  }

  tryAgainBtn.addEventListener('click', function () {
    if (state.endedBusy) return;
    state.endedBusy = true;
    tryAgainBtn.disabled = true;
    endedStatus.hidden = false;
    endedStatus.className = 'ended-status';
    endedStatus.textContent = COPY.looking;
    // Make sure a socket is trying too, then poll for up to 3 s.
    if (!state.wsOpen) connect();
    endedProbe(Date.now());
  });

  // probeSession fetches /api/session and applies the answer: a 401 (or
  // paired=false) returns to S1 with the unlinked line, a live answer updates
  // the screens (foundSession on S6 when the link is back).
  function probeSession() {
    fetchJSON('GET', withSel('/api/session'), null, 5000).then(function (res) {
      if (res.status === 401) { state.everPaired = true; goPair(true); return; }
      if (res.status !== 200 || !res.data) return;
      if (res.data.paired === false) { state.everPaired = true; goPair(true); return; }
      if (state.screen === 'ended') {
        if (res.data.linkAlive || sessionsOf(res.data).length) foundSession(res.data);
        return;
      }
      if (state.screen === 'session') applySnapshot(res.data);
    });
  }

  // ---------- Link-lost banner: tap to retry now ----------
  // The visible words stay the approved line; a tap cancels the backoff and
  // connects at once (or probes the session when the socket is still up but
  // the bridge link is gone).
  function retryNow() {
    if (state.screen !== 'session') return;
    if (!state.wsOpen) {
      if (state.retryTimer) { clearTimeout(state.retryTimer); state.retryTimer = null; }
      state.retryIndex = 0;
      state.connecting = true;
      connect();
      return;
    }
    if (state.snapshot && !state.snapshot.linkAlive && !choosing(state.snapshot)) probeSession();
  }

  if (linkBanner) {
    linkBanner.addEventListener('click', function () { retryNow(); });
  }

  // ---------- Reconnect when the phone comes back ----------
  // A backgrounded app wakes with a dead socket or a stale snapshot; on
  // S2/S6 reconnect (or probe) at once so a waiting card is never lost.
  function reconnectOnWake() {
    if (document.visibilityState && document.visibilityState !== 'visible') return;
    if (state.screen !== 'session' && state.screen !== 'ended') return;
    if (!state.wsOpen) {
      if (state.screen === 'session' && state.wsEverOpened) state.connecting = false;
      if (state.retryTimer) { clearTimeout(state.retryTimer); state.retryTimer = null; }
      state.retryIndex = 0;
      connect();
    } else {
      probeSession();
    }
  }

  document.addEventListener('visibilitychange', reconnectOnWake);
  window.addEventListener('pageshow', reconnectOnWake);
  window.addEventListener('online', reconnectOnWake);

  // A phone browser and its Home Screen app keep separate cookies, so
  // pairing in the browser does not carry over: pair from the Home Screen
  // app itself. The hint shows on touch screens outside that app.
  function wantsHomeScreenHint() {
    var standalone = window.navigator.standalone === true ||
      (window.matchMedia && window.matchMedia('(display-mode: standalone)').matches);
    var touch = window.matchMedia && window.matchMedia('(pointer: coarse)').matches;
    return !standalone && !!touch;
  }

  // ---------- Boot ----------
  function boot() {
    show('hide-all');
    fetchJSON('GET', withSel('/api/session'), null, 8000).then(function (res) {
      if (res.status === 200 && res.data) {
        state.snapshot = res.data;
        if (res.data.paired) {
          state.everPaired = true;
          state.connecting = true;
          openSessionScreen();
          connect();
          return;
        }
        goPair(false);
        return;
      }
      if (res.status === 401) {
        // No valid cookie. A browser that held Nod before gets the unlinked line.
        goPair(wasLikelyPaired());
        return;
      }
      goPair(false);
      if (res.status === 0) setError(COPY.errNoConn);
    });
  }

  digitInputs.forEach(function (i) { i.value = ''; });
  updatePairButton();
  boot();

  // A tiny read-only hook for tests and debugging (no data, no token).
  window.__nod = { state: state, copy: COPY };
})();
