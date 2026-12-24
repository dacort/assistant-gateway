import Foundation

/// The script behind snapshots and aiming. It runs in every frame in its own content world, so pages
/// can't see or change it. It reads, scrolls and focuses; every click and keystroke is a real event.
/// Contents of private fields are never returned, so they never reach Swift.
enum PageScript {
    static let source: String = {
        let config = ["names": SafetyRules.privateFieldNames, "autocomplete": SafetyRules.privateAutocomplete]
        let json = String(decoding: try! JSONSerialization.data(withJSONObject: config), as: UTF8.self)
        return body.replacingOccurrences(of: "__CONFIG__", with: json)
    }()

    /// Runs in the page's own world. WebKit can ask macOS for microphone or location access before it asks
    /// our delegate, which would put a system prompt in front of the person. So these fail in the page first,
    /// the way a refusal does. The delegate still says no to anything that gets around this.
    static let refusals = #"""
(() => {
  const no = () => Promise.reject(new DOMException('The request is not allowed.', 'NotAllowedError'));
  const put = (o, k, f) => { if (o && k in o) Object.defineProperty(o, k, { value: f, writable: true, configurable: true }); };
  const media = window.MediaDevices && MediaDevices.prototype, geo = window.Geolocation && Geolocation.prototype;
  put(media, 'getUserMedia', function getUserMedia() { return no(); });
  put(media, 'getDisplayMedia', function getDisplayMedia() { return no(); });
  const refuse = bad => { if (typeof bad === 'function') setTimeout(() => bad({ code: 1, message: 'User denied Geolocation', PERMISSION_DENIED: 1, POSITION_UNAVAILABLE: 2, TIMEOUT: 3 }), 0); };
  put(geo, 'getCurrentPosition', function getCurrentPosition(ok, bad) { refuse(bad); });
  put(geo, 'watchPosition', function watchPosition(ok, bad) { refuse(bad); return 1; });
})();
"""#

    private static let body = #"""
(() => {
  if (window.__agent) return;
  const cfg = __CONFIG__;
  const privateNames = cfg.names.map(p => new RegExp(p)), privateAuto = cfg.autocomplete.map(p => new RegExp(p));
  const token = crypto.getRandomValues(new Uint32Array(4)).join('-');
  const MSG = '__agentFrame', LIMIT = 400000, NODES = 60000;
  const hello = () => webkit.messageHandlers.agent.postMessage({ token, main: window === top });

  // A frame can't learn its own offset across origins, so each child sends its parent a one-time number
  // and the parent matches the sender to its <iframe>. This listener is first, so the page never sees it.
  const kids = new Map();
  addEventListener('message', e => {
    const n = e.data && e.data[MSG]; if (typeof n !== 'string') return;
    e.stopImmediatePropagation();
    if (kids.has(n)) return;
    const seek = r => { for (const f of r.querySelectorAll('*')) { if (/^I?FRAME$/.test(f.tagName) && f.contentWindow === e.source) return f; if (f.shadowRoot) { const x = seek(f.shadowRoot); if (x) return x; } } return null; };
    const f = seek(document); if (f) kids.set(n, f);
  }, true);
  // Pages restored by Back keep this script but were dropped from the app's list of frames.
  addEventListener('pageshow', e => { if (e.persisted) hello(); }, true);

  // ---- private fields

  const TEXT = new Set(['text', 'search', 'email', 'url', 'tel', 'number', 'password', 'date', 'time', 'month', 'week', 'datetime-local', '']);
  const wasPassword = new WeakSet(), agentText = new WeakMap();
  const isInput = el => el.tagName === 'INPUT', isEditable = el => el.isContentEditable && !(el.parentElement && el.parentElement.isContentEditable);
  const isField = el => (isInput(el) && TEXT.has(el.type)) || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || isEditable(el);
  const words = s => String(s || '').replace(/([a-z0-9])([A-Z])/g, '$1 $2').toLowerCase().split(/[^\p{L}\p{N}]+/u).filter(Boolean).join(' ');
  // Text of an element without what is inside its fields: textContent and innerText include textarea and editable contents.
  const textOf = n => n.nodeType === 3 ? n.data : n.nodeType !== 1 || /^(SCRIPT|STYLE|TEXTAREA|SELECT)$/.test(n.tagName) || n.isContentEditable ? '' : [...n.childNodes].map(textOf).join('') + ' ';
  const labelText = el => [...(el.labels || [])].map(textOf).join(' ').slice(0, 200);
  const isPrivate = el => {
    if (!isField(el)) return false;
    if (isInput(el) && el.type === 'password') wasPassword.add(el);
    if (wasPassword.has(el)) return true;
    const auto = (el.getAttribute('autocomplete') || '').toLowerCase();
    if (privateAuto.some(r => r.test(auto))) return true;
    return [el.getAttribute('name'), el.id, el.getAttribute('placeholder'), el.getAttribute('aria-label'), el.getAttribute('data-testid'), el.title, labelText(el)]
      .some(s => { const w = words(s); return w && privateNames.some(r => r.test(w)); });
  };
  // "Show password" turns the field into a plain one; remember what it was.
  new MutationObserver(ms => { for (const m of ms) if (m.oldValue === 'password') wasPassword.add(m.target); })
    .observe(document, { subtree: true, attributes: true, attributeFilter: ['type'], attributeOldValue: true });

  // ---- visibility and naming

  const SEL = 'a[href],area[href],button,input:not([type=hidden]),select,textarea,summary,[role=button],[role=link],[role=menuitem],[role=menuitemradio],[role=menuitemcheckbox],[role=tab],[role=checkbox],[role=radio],[role=switch],[role=combobox],[role=option],[role=textbox],[role=searchbox],[contenteditable=""],[contenteditable=true],[contenteditable=plaintext-only],[onclick],[tabindex]:not([tabindex="-1"])';
  const up = n => n.assignedSlot || n.parentNode || n.host || null;
  const within = (n, el) => { for (; n; n = up(n)) if (n === el) return true; return false; };
  const clean = s => String(s || '').replace(/[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u202a-\u202e\u2060-\u206f\ufeff\u{e0000}-\u{e007f}]/gu, m => /\s/.test(m) ? ' ' : '');
  // Page text must not be able to look like one of our element refs or frame markers. This has to see the
  // finished line, since a page can spread either over several elements. Our own brackets are \u0001 until
  // then, which clean() never lets through from a page.
  const honest = s => s.replace(/[\[［](?=\s*s\s*\d+\s*e\s*\d)/gi, '(').replace(/^(?=[-\u2010-\u2015\u2212](\s*[-\u2010-\u2015\u2212]){2})/, '\\').replace(/\u0001/g, '[');
  const short = (s, n = 100) => { s = clean(s).replace(/\s+/g, ' ').trim(); return s.length > n ? s.slice(0, n - 1) + '…' : s; };
  const onPage = r => r.width >= 2 && r.height >= 2 && r.right + scrollX > 0 && r.bottom + scrollY > 0;
  const clipped = (cs, r) => /^rect\((0|1)px[, ]+(0|1)px[, ]+(0|1)px[, ]+(0|1)px\)$/.test(cs.clip) || /^inset\((50|100)%/.test(cs.clipPath)
    || (cs.overflowX !== 'visible' && cs.display !== 'inline' && cs.display !== 'contents' && (r.width <= 1 || r.height <= 1));
  // Also covers what style alone doesn't show, such as the contents of a closed <details>.
  const rendered = el => !el.checkVisibility || el.checkVisibility() || getComputedStyle(el).display === 'contents';
  const seen = el => {
    if (!rendered(el) || !onPage(el.getBoundingClientRect()) || getComputedStyle(el).visibility !== 'visible') return false;
    for (let n = el; n; n = up(n)) if (n.nodeType === 1) { const cs = getComputedStyle(n); if (cs.display === 'none' || +cs.opacity < 0.05 || clipped(cs, n.getBoundingClientRect())) return false; }
    return true;
  };
  const inner = el => { if (el.isContentEditable || isField(el)) return ''; if (el.querySelector('[contenteditable]')) return textOf(el); return el.innerText || (el.shadowRoot ? [...el.shadowRoot.children].map(c => c.innerText || '').join(' ') : ''); };
  const byIds = (el, a) => (el.getAttribute(a) || '').split(/\s+/).filter(Boolean).map(i => { const t = el.getRootNode().getElementById?.(i); return t && !isField(t) ? textOf(t) : ''; }).join(' ');
  const pictures = el => [...el.querySelectorAll('img[alt],svg title,[aria-label]')].slice(0, 4).map(i => i.getAttribute('alt') || i.getAttribute('aria-label') || i.textContent).join(' ');
  const pressable = el => isInput(el) && ['submit', 'button', 'reset', 'image'].includes(el.type);
  const nameOf = el => short(byIds(el, 'aria-labelledby')) || short(el.getAttribute('aria-label')) || short(labelText(el)) || (pressable(el) ? short(el.value || el.alt || el.type) : '')
    || short(inner(el)) || short(el.getAttribute('placeholder')) || short(el.getAttribute('title')) || short(pictures(el)) || (isField(el) ? short(el.getAttribute('name')) : '');
  const roleOf = el => {
    const r = el.getAttribute('role'); if (r) return short(r, 20);
    const t = el.tagName;
    if (t === 'A' || t === 'AREA') return 'link'; if (t === 'SUMMARY') return 'button'; if (t === 'SELECT') return 'select'; if (t === 'TEXTAREA' || isEditable(el)) return 'textbox';
    if (t === 'LABEL') return el.control ? el.control.type : 'label';
    if (isInput(el)) return TEXT.has(el.type) ? (el.type === 'text' || !el.type ? 'textbox' : el.type + ' field') : pressable(el) ? 'button' : el.type;
    return t === 'BUTTON' ? 'button' : 'clickable';
  };
  const valueOf = (el, mask) => {
    if (isPrivate(el)) return ' (private: only the person can see or fill this)';
    if (el.tagName === 'SELECT') {
      const o = el.selectedOptions[0], ours = agentText.get(el) === el.value, stock = o && (o.defaultSelected || (el.selectedIndex === 0 && ![...el.options].some(x => x.defaultSelected)));
      const list = [...el.options].slice(0, 40).map(x => short(x.label || x.text, 50)).join(' | ') + (el.options.length > 40 ? ' | …' : '');
      return (mask && !ours && !stock ? ' (changed)' : ' = "' + short(o ? o.label || o.text : '', 50) + '"') + ' options: ' + list;
    }
    const v = isEditable(el) ? el.innerText : el.value;
    if (!v || !v.trim()) return ' (empty)';
    return mask && agentText.get(el) !== v ? ' (filled in)' : ' = "' + short(v, 300) + '"';
  };
  const stateOf = (el, mask) => {
    const c = el.tagName === 'LABEL' && el.control ? el.control : el, s = [];
    if (c.disabled || el.getAttribute('aria-disabled') === 'true') s.push('disabled');
    if (/^(checkbox|radio)$/.test(c.type || '') ? c.checked : el.getAttribute('aria-checked') === 'true') s.push('checked');
    if (el.getAttribute('aria-selected') === 'true' || (el.getAttribute('aria-current') || 'false') !== 'false') s.push('selected');
    const x = el.getAttribute('aria-expanded'); if (x) s.push(x === 'true' ? 'expanded' : 'collapsed');
    let out = s.length ? ' (' + s.join(', ') + ')' : '';
    if (el.tagName === 'A' && el.host && el.host !== location.host && /^https?:$/.test(el.protocol)) out += ' → ' + short(el.hostname, 80);
    return out + (isField(el) ? valueOf(el, mask) : '');
  };

  // ---- snapshot

  let refs = new Map();
  // What must stay the same for a ref to be used. Not the role: search boxes change theirs when focused,
  // and the safety rules look at the element afresh each time anyway.
  const print = el => [el.tagName, el.type || '', nameOf(el), el.getAttribute('href') || ''].join('\u0001');
  const snapshot = ({ prefix, start, mask }) => {
    refs = new Map();
    let n = start, count = 0, size = 0, cur = '', truncated = false;
    const parts = [], styles = new Map();
    const css = el => { let s = styles.get(el); if (!s) styles.set(el, s = getComputedStyle(el)); return s; };
    const flush = () => { const s = honest(cur.replace(/\s+/g, ' ').trim()); cur = ''; if (s && !/^[-|#\s]+$/.test(s)) { parts.push(s); size += s.length + 1; } };
    const put = el => { const id = prefix + 'e' + ++n; refs.set(id, { el, print: print(el) }); const name = nameOf(el); return `\u0001${id}] ${roleOf(el)}${name ? ' "' + name.replace(/"/g, "'") + '"' : ''}${stateOf(el, mask)}`; };
    const camouflaged = el => {
      const c = css(el).webkitTextFillColor || css(el).color;
      if (/^rgba\(.*, 0(\.0\d*)?\)$/.test(c)) return !/text/.test(css(el).webkitBackgroundClip || css(el).backgroundClip || '');
      for (let p = el; p && p.nodeType === 1; p = p.parentElement) {
        const s = css(p);
        if (s.backgroundImage !== 'none') return false;
        if (!/^rgba\(.*, 0\)$/.test(s.backgroundColor)) return s.backgroundColor === c;
        // Something positioned may sit on a picture we can't see from here, so assume it is readable.
        if (s.position !== 'static') return false;
      }
      return false;
    };
    const readable = t => {
      const p = t.parentElement || (t.parentNode && t.parentNode.host); if (!p) return false;
      const s = css(p);
      if (s.visibility !== 'visible' || parseFloat(s.fontSize) <= 2) return false;
      const g = document.createRange(); g.selectNodeContents(t);
      const r = g.getBoundingClientRect();
      return r.width > 0 && r.height > 0 && r.right + scrollX > 0 && r.bottom + scrollY > 0 && !camouflaged(p);
    };
    const visit = (node, inControl) => {
      if (truncated) return;
      if (++count > NODES || size > LIMIT) { truncated = true; return; }
      if (node.nodeType === 3) { if (/\S/.test(node.data)) { if (readable(node)) cur += clean(node.data); } else cur += ' '; return; }
      if (node.nodeType !== 1 || /^(SCRIPT|STYLE|NOSCRIPT|TEMPLATE|HEAD|OPTION|DATALIST|CANVAS|AUDIO|VIDEO|OBJECT|EMBED)$/.test(node.tagName)) return;
      const s = css(node), box = node.getBoundingClientRect();
      if (s.display === 'none' || +s.opacity < 0.05) {
        // Styled checkboxes hide the real input; their label stands in for it below.
        return;
      }
      if (clipped(s, box) || !rendered(node)) return;
      if (/^I?FRAME$/.test(node.tagName)) {
        if (!onPage(box) || s.visibility !== 'visible') return;
        flush(); let id = null; for (const [k, f] of kids) if (f === node) id = k;
        parts.push({ frame: id }); return;
      }
      const block = !/^(inline|contents)/.test(s.display), tag = node.tagName;
      if (tag === 'BR') { flush(); return; }
      if (block) flush();
      if (/^H[1-6]$/.test(tag)) cur += '#'.repeat(+tag[1]) + ' '; else if (tag === 'LI') cur += '- '; else if (/^T[DH]$/.test(tag)) cur += '| ';
      let control = node.matches(SEL) && !(node.tagName !== 'A' && inControl && node.matches('[tabindex]') && !node.matches('button,input,select,textarea,[role]'));
      if (tag === 'LABEL') control = !!node.control && /^(checkbox|radio)$/.test(node.control.type) && !seen(node.control);
      if (!control && !inControl && s.cursor === 'pointer' && node.parentElement && css(node.parentElement).cursor !== 'pointer' && tag !== 'LABEL') {
        const t = inner(node); control = t.trim() && t.length <= 80 && !node.querySelector(SEL);
      }
      if (control && s.visibility === 'visible' && (onPage(box) || (box.width === 0 && inner(node).trim() && [...node.children].some(c => onPage(c.getBoundingClientRect()))))) {
        cur += ' ' + put(node) + ' ';
        // A field's own text is its value, which only valueOf may decide to show.
        const deep = !isField(node) && !pressable(node) && (inner(node).length > 100 || node.querySelector(SEL));
        if (deep) { flush(); kidsOf(node).forEach(c => visit(c, true)); flush(); }
      } else if (!isField(node)) kidsOf(node).forEach(c => visit(c, inControl));
      if (block) flush(); else if (tag !== 'SPAN' && control) cur += ' ';
    };
    const kidsOf = el => el.tagName === 'SLOT' ? (el.assignedNodes().length ? el.assignedNodes() : [...el.childNodes]) : [...(el.shadowRoot || el).childNodes];
    if (document.body) visit(document.body, false);
    flush();
    return { parts, truncated, last: n };
  };

  // ---- facts for the safety rules

  const deepAll = (root, sel, out = []) => { for (const el of root.querySelectorAll('*')) { if (el.matches(sel)) out.push(el); if (el.shadowRoot) deepAll(el.shadowRoot, sel, out); } return out; };
  const formOf = el => el.form || el.closest?.('form') || null;
  const formPrivate = f => !!f && [...f.elements].some(isPrivate);
  const submitsForm = el => (el.tagName === 'BUTTON' && el.type === 'submit' || isInput(el) && /^(submit|image)$/.test(el.type)) && !!formOf(el);
  const facts = el => {
    const f = formOf(el), sub = submitsForm(el), text = inner(el);
    return {
      tag: el.tagName.toLowerCase(), type: String(el.type || ''), role: el.getAttribute('role') || '',
      names: [byIds(el, 'aria-labelledby'), el.getAttribute('aria-label'), text.length <= 160 ? text : '', pressable(el) ? el.value : '', el.getAttribute('title'), el.getAttribute('alt'), text.length <= 160 ? pictures(el) : '']
        .map(s => String(s || '').slice(0, 200)).filter(s => s.trim()),
      ids: [el.id, el.getAttribute('name'), el.getAttribute('data-testid'), el.getAttribute('data-test'), el.getAttribute('data-action')].filter(Boolean).map(s => String(s).slice(0, 200)),
      href: el.tagName === 'A' || el.tagName === 'AREA' ? String(el.getAttribute('href')?.startsWith('#') ? '#' : el.href) : null,
      submits: sub, formAction: f ? String(sub && el.hasAttribute('formaction') ? el.formAction : f.getAttribute('action') ? new URL(f.getAttribute('action'), document.baseURI).href : location.href) : null,
      formPrivate: formPrivate(f),
    };
  };
  const chain = (from, stop) => {
    const out = [];
    for (let n = from; n && out.length < 6; n = up(n)) if (n.nodeType === 1 && !/^(BODY|HTML)$/.test(n.tagName) && (n === stop || n.matches(SEL) || n.tagName === 'LABEL')) out.push(facts(n));
    return out;
  };

  // ---- aiming

  const deepHit = (x, y) => { let h = document.elementFromPoint(x, y); while (h && h.shadowRoot) { const i = h.shadowRoot.elementFromPoint(x, y); if (!i || i === h) break; h = i; } return h; };
  const active = () => { let a = document.activeElement; while (a && a.shadowRoot && a.shadowRoot.activeElement) a = a.shadowRoot.activeElement; return a || document.body; };
  const get = id => { const r = refs.get(id); return r && r.el.isConnected && print(r.el) === r.print ? r.el : null; };
  const aim = el => {
    const rects = [...el.getClientRects()].filter(r => r.width > 1 && r.height > 1).sort((a, b) => b.width * b.height - a.width * a.height);
    const r = rects[0] || el.getBoundingClientRect(); let fallback = null, by = null;
    for (const [fx, fy] of [[.5, .5], [.25, .5], [.75, .5], [.5, .25], [.5, .75]]) {
      const x = r.left + r.width * fx, y = r.top + r.height * fy;
      if (x <= 0 || y <= 0 || x >= innerWidth || y >= innerHeight) continue;
      const h = deepHit(x, y);
      if (!within(h, el)) { by = by || h; continue; }
      let c = h; while (c && c !== el && !(c.nodeType === 1 && c.matches(SEL))) c = up(c);
      if (c === el) return { x, y, el: h };
      fallback = fallback || { x, y, el: h };
    }
    return fallback || { by };
  };
  let guard = null;
  const allowed = (e, kind) => {
    if (!guard || guard.kind !== kind || Date.now() > guard.until) return true;
    const ok = guard.el && within(e.composedPath()[0], guard.el);
    if (ok) guard.reached = true; else { guard.stopped = true; e.preventDefault(); e.stopImmediatePropagation(); }
    return ok;
  };
  // The page may move things between our check and the event, so the check is repeated inside the event.
  for (const t of ['pointerdown', 'mousedown']) addEventListener(t, e => allowed(e, 'mouse'), { capture: true, passive: false });
  for (const t of ['keydown', 'keypress', 'beforeinput']) addEventListener(t, e => allowed(e, 'key'), { capture: true, passive: false });
  const EVENTS = ['pointerup', 'mouseup', 'click'];
  for (const t of EVENTS) addEventListener(t, e => { if (guard && guard.kind === 'mouse' && guard.stopped && !guard.reached) { e.preventDefault(); e.stopImmediatePropagation(); } }, { capture: true, passive: false });

  const api = {
    ping: () => ({ url: location.href }),
    announce: ({ n }) => { if (window !== top) parent.postMessage({ [MSG]: n }, '*'); return {}; },
    /// Which announced children are really showing.
    children: () => { const out = []; for (const [n, f] of kids) if (f.isConnected && seen(f)) out.push(n); return { shown: out }; },
    forget: () => { kids.clear(); return {}; },
    signals: () => {
      const fs = deepAll(document, 'input,select').filter(el => isField(el) && seen(el));
      const text = el => words([el.getAttribute('name'), el.id, el.getAttribute('placeholder'), labelText(el)].join(' '));
      return {
        signIn: fs.some(el => el.type === 'password' || /(^|\s)(username|current-password|new-password|one-time-code)(\s|$)/.test((el.getAttribute('autocomplete') || '').toLowerCase())),
        payment: fs.some(el => !/gift|promo|coupon|loyalty/.test(text(el)) && (/(^|\s)cc-(number|csc|exp)/.test((el.getAttribute('autocomplete') || '').toLowerCase()) || /\b(card ?number|cvv|cvc)\b/.test(text(el)))),
      };
    },
    snapshot,
    inspect: ({ ref }) => {
      const el = get(ref); if (!el) return { stale: true };
      const c = el.tagName === 'LABEL' && el.control ? el.control : el;
      return { tag: el.tagName.toLowerCase(), type: String(el.type || ''), role: roleOf(el), name: nameOf(el), field: isField(el), private: isPrivate(el), formPrivate: formPrivate(formOf(el)),
        disabled: !!c.disabled || el.getAttribute('aria-disabled') === 'true', readOnly: !!el.readOnly, multiline: el.tagName === 'TEXTAREA' || isEditable(el), chain: chain(el, el) };
    },
    locate: ({ ref }) => {
      const el = get(ref); if (!el) return { stale: true };
      let a = aim(el);
      if (!a.el) { el.scrollIntoView({ block: 'center', inline: 'center', behavior: 'instant' }); a = aim(el); }
      if (!a.el) return { covered: a.by ? a.by.tagName.toLowerCase() : 'nothing' };
      return { x: a.x, y: a.y, chain: chain(a.el, el) };
    },
    /// Turns a point inside a child frame into one in this frame.
    offset: ({ n, x, y }) => {
      const f = kids.get(n); if (!f || !f.isConnected) return { stale: true };
      const pos = () => { const r = f.getBoundingClientRect(), s = getComputedStyle(f); return [r.left + f.clientLeft + parseFloat(s.paddingLeft) + x, r.top + f.clientTop + parseFloat(s.paddingTop) + y]; };
      let [px, py] = pos();
      if (px <= 0 || py <= 0 || px >= innerWidth || py >= innerHeight) { scrollBy({ left: px - innerWidth / 2, top: py - innerHeight / 2, behavior: 'instant' }); [px, py] = pos(); }
      const h = deepHit(px, py);
      return h === f ? { x: px, y: py } : { covered: h ? h.tagName.toLowerCase() : 'nothing' };
    },
    arm: ({ ref, kind, focused }) => { // Clicking into a field may rename it (a label turning into a hint), so for keys being the same element is enough.
      const r = refs.get(ref), el = focused ? active() : !ref ? null : kind === 'key' ? (r && r.el.isConnected ? r.el : null) : get(ref); guard = { kind, el, until: Date.now() + 60000 }; return { ok: !!el }; },
    disarm: () => { const g = guard; guard = null; return { reached: !!(g && g.reached), stopped: !!(g && g.stopped) }; },
    focus: ({ ref }) => { const el = get(ref); if (!el) return { stale: true }; el.scrollIntoView({ block: 'nearest', behavior: 'instant' }); el.focus({ preventScroll: true }); return {}; },
    /// Is the keyboard still pointed at this field, and is the field still one we may type in?
    holds: ({ ref }) => { const r = refs.get(ref), el = r && r.el, a = active(); return { ok: !!el && el.isConnected && within(a, el) && document.hasFocus() && !isPrivate(el) && !isPrivate(a) }; },
    selectAll: ({ ref }) => { const el = refs.get(ref)?.el; if (!el) return { stale: true }; if (el.select) el.select(); else getSelection().selectAllChildren(el); return {}; },
    typed: ({ ref }) => { const el = refs.get(ref)?.el; if (!el || isPrivate(el)) return {}; const v = isEditable(el) ? el.innerText : el.value; agentText.set(el, v); return { value: short(el.tagName === 'SELECT' ? el.selectedOptions[0]?.label : v, 300) }; },
    options: ({ ref }) => { const el = get(ref); return el && el.options ? { options: [...el.options].map(o => (o.label || o.text).replace(/\s+/g, ' ').trim()), disabled: [...el.options].map(o => o.disabled), selected: el.selectedIndex } : { stale: true }; },
    /// What Enter or Space would act on. Enter in a text field presses the form's default button.
    focused: () => {
      const el = active(), f = formOf(el);
      if (/^I?FRAME$/.test(el.tagName)) return { inFrame: true };
      const c = chain(el, el);
      if (f && isField(el) && el.tagName !== 'TEXTAREA' && !isEditable(el)) { const b = [...f.elements].find(submitsForm); c.push(b ? facts(b) : { ...facts(f), submits: true, tag: 'form' }); }
      // Enter in a larger box often sends too, in chats and comment forms.
      else if (f && isField(el) && el.tagName !== 'SELECT') { const b = [...f.elements].find(submitsForm); if (b) c.push(facts(b)); }
      return { private: isPrivate(el), field: isField(el), hasFocus: document.hasFocus(), chain: c };
    },
    scroll: () => { const d = document.scrollingElement || document.documentElement; return { top: Math.round(scrollY), height: d ? d.scrollHeight : 0, view: innerHeight }; },
  };
  window.__agent = { token, call: (f, a) => JSON.stringify(api[f](a)) };
  hello();
})();
"""#
}
