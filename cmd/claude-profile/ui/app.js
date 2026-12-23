"use strict";

const POLL_MS = 5000; // rereads the cache on disk; starts nothing
const HOUR = 3600e3;
const LIMITS = [
  { key: "session", name: "5-hour Session", length: 5 * HOUR },
  { key: "week", name: "Week", length: 7 * 24 * HOUR },
];
const DEFAULTS = { auto: 5, sort: "room", alert: 0, theme: "auto", blocks: "fill", hidden: [], blank: false, class: "", days: 7 };

const $ = (id) => document.getElementById(id);
const settings = loadSettings();
let accounts = [];
let paces = {}; // profile -> percent per hour lately
let refreshing = false;
let view = location.pathname === "/usage/history" ? "history" : "now";
let past = {}; // profile -> readings, for the History view
let lastAuto = 0; // when a refresh last started; 0 lets opening the page start one

function loadSettings() {
  try {
    return { ...structuredClone(DEFAULTS), ...JSON.parse(localStorage.getItem("settings")) };
  } catch {
    return structuredClone(DEFAULTS);
  }
}

// The server keeps the settings, so every browser has the same ones. The copy
// in this one only spares the page a flash of the wrong theme on opening.
let saves = 0; // bumped on every change, so an answer from before it is ignored
let saving = 0;

function changedSettings() {
  // Only what was changed, so a better default still reaches everyone else.
  return Object.fromEntries(Object.entries(settings).filter(([k, v]) => JSON.stringify(v) !== JSON.stringify(DEFAULTS[k])));
}

async function saveSettings() {
  saves++;
  saving++;
  const body = JSON.stringify(changedSettings());
  try { localStorage.setItem("settings", body); } catch { /* private window */ }
  try {
    await fetch("/api/settings", { method: "PUT", headers: { "X-Claude-Profile": "1" }, body });
  } catch { /* the next poll reports a stopped dashboard */ }
  saving--;
}

// Takes on what the server has. It has nothing the first time, when this
// browser may still hold settings from before the server kept them.
function adoptSettings(stored) {
  if (!stored) {
    if (Object.keys(changedSettings()).length) saveSettings();
    return;
  }
  if (JSON.stringify(stored) === JSON.stringify(changedSettings())) return;
  Object.assign(settings, structuredClone(DEFAULTS), stored);
  try { localStorage.setItem("settings", JSON.stringify(stored)); } catch { /* private window */ }
  for (const id of ["auto", "sort", "alert"]) $(id).value = String(settings[id]);
  $("blank").checked = settings.blank;
  applyTheme();
  drawView();
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

// What refreshes and notifies: everything not hidden in Settings. The class
// filter only narrows what is on screen.
const shown = () => accounts.filter((a) => !settings.hidden.includes(a.profile));
const classes = () => [...new Set(shown().map((a) => a.class))].sort();
const inView = () => {
  const only = classes().includes(settings.class) ? settings.class : "";
  return shown().filter((a) => (!only || a.class === only) && (settings.blank || hasData(a)));
};
// Accounts without data stay out of view but are still refreshed, so one shows
// up by itself once it is signed in.
const hasData = (a) => Boolean(a.session || a.week || a.other_limits);

// ---- numbers -------------------------------------------------------------

const used = (a, key) => a[key]?.used_percent ?? null;
// The number shown is rounded up, so 100 can still have a little left.
const exact = (w) => w?.used_percent_precise ?? w?.used_percent ?? null;
const full = (w) => exact(w) >= 100;
const leftOf = (w) => (w?.resets_in_seconds != null ? new Date(w.resets_at) - Date.now() : null);

// Every limit that stops the account when it runs out. One for a single model
// does not: the others still work.
const blocking = (a) => [a.session, a.week, ...(a.other_limits ?? []).filter((l) => !l.scoped)].filter(Boolean);
// Paid usage takes over at 100%, until its own cap.
const paying = (a) => Boolean(a.extra_usage && !a.extra_usage.limit_reached);

// What an account can still take is set by whichever limit is closest. Null
// when either is unknown: guessing would recommend a signed-out account.
function room(a) {
  if (!a.session || !a.week) return null;
  const known = blocking(a).map(exact);
  return known.includes(null) ? null : Math.max(0, 100 - Math.max(...known));
}

// The server grades each limit; the numbers are for when it did not.
function severity(percent, graded) {
  const known = { normal: "", warning: "warning", critical: "critical" };
  if (graded in known) return known[graded];
  if (percent >= 90) return "critical";
  if (percent >= 75) return "warning";
  return "";
}

function duration(ms) {
  const minutes = Math.max(1, Math.round(ms / 60e3));
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const two = (big, unit, small, sub) => small ? `${big}${unit} ${small}${sub}` : `${big}${unit}`;
  if (hours < 24) return two(hours, "h", minutes % 60, "m");
  return two(Math.floor(hours / 24), "d", hours % 24, "h");
}

// 24-hour, as the command line prints it; the day only when it is not today.
function clock(date) {
  const time = date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  if (date.toDateString() === new Date().toDateString()) return time;
  return `${date.toLocaleDateString([], { weekday: "short" })} ${time}`;
}

const ageMs = (a) => Date.now() - new Date(a.fetched_at);
const ago = (ms) => (ms < 60e3 ? "just now" : `${duration(ms)} ago`);

const timeLeft = (a, key) => leftOf(a[key]);

// When the limit runs out at the recent pace, in percent per hour, or at the
// window's average when the history is too short to have one. Null when it
// lasts or nearly does, or too little has passed to say.
function runsOutIn(percent, left, length, recent) {
  if (percent === null || left === null || percent <= 0 || percent >= 100) return null;
  const passed = length - left;
  if (recent == null && passed < length / 10) return null;
  const pace = recent ?? percent / (passed / HOUR);
  if (pace <= 0) return null;
  const ms = ((100 - percent) / pace) * HOUR;
  return ms < left * 0.8 ? ms : null;
}

function sorted(list) {
  const by = {
    name: () => 0,
    room: (a, b) => (room(b) ?? -1) - (room(a) ?? -1),
    reset: (a, b) => resetTime(a) - resetTime(b),
  }[settings.sort] ?? (() => 0);
  // Accounts with nothing to show go last, whatever the order.
  const blank = (a) => (hasData(a) ? 0 : 1);
  return [...list].sort((a, b) => blank(a) - blank(b) || by(a, b) || a.profile.localeCompare(b.profile));
}

function resetTime(a) {
  const at = a.session?.resets_in_seconds != null ? new Date(a.session.resets_at).getTime() : NaN;
  return Number.isNaN(at) ? Number.MAX_SAFE_INTEGER : at;
}

// ---- drawing -------------------------------------------------------------

const rows = new Map(); // profile -> element, kept so bars animate and focus survives

function draw() {
  const list = sorted(inView());
  drawClasses();
  drawUpdated();
  const box = $("accounts");
  for (const [name, row] of rows) {
    if (!list.some((a) => a.profile === name)) { row.remove(); rows.delete(name); }
  }
  const picked = pick(list);
  box.style.setProperty("--rows", Math.max(1, list.length));
  box.style.setProperty("--live", Math.max(1, list.filter(hasData).length));
  list.forEach((a, i) => {
    if (!rows.has(a.profile)) rows.set(a.profile, el("article", "account"));
    const row = rows.get(a.profile);
    if (box.children[i] !== row) box.insertBefore(row, box.children[i] ?? null);
    drawAccount(row, a, picked?.profile === a.profile ? picked.badge : "");
  });
  drawNotice(list);
}

function drawClasses() {
  const box = $("classes");
  const names = classes();
  box.hidden = names.length < 2;
  const want = ["", ...names];
  if (box.dataset.names !== want.join()) {
    box.dataset.names = want.join();
    box.replaceChildren(...want.map((name) => {
      const b = el("button", "", name || "All");
      b.addEventListener("click", () => { settings.class = name; saveSettings(); draw(); });
      return b;
    }));
  }
  const active = names.includes(settings.class) ? settings.class : "";
  want.forEach((name, i) => box.children[i].setAttribute("aria-pressed", String(name === active)));
}

function drawUpdated() {
  const ages = shown().filter((a) => a.fetched_at).map(ageMs);
  const text = ages.length ? `Updated ${ago(Math.min(...ages))}` : "";
  setText($("updated"), text);
  setText($("foot-updated"), text);
  setText($("foot-clock"), new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }));
}

function part(row, name, make) {
  let node = row.querySelector(`[data-part="${name}"]`);
  if (!node) {
    node = make();
    node.dataset.part = name;
    row.append(node);
  }
  return node;
}

function setText(node, text) {
  if (node.textContent !== text) node.textContent = text;
}

function drawAccount(row, a, badge) {
  const who = part(row, "who", () => {
    const n = el("div", "who");
    n.append(el("h2"), el("span", "badge"), el("span", "age"));
    return n;
  });
  setText(who.children[0], a.profile);
  setText(who.children[1], badge);
  who.children[1].hidden = !badge;
  // The header says how fresh the page is; an account speaks up only when it lags.
  const lags = a.fetched_at && ageMs(a) > 20 * 60e3;
  setText(who.children[2], lags ? `Updated ${ago(ageMs(a))}` : "");
  who.children[2].hidden = !lags;

  const has = hasData(a);
  for (const limit of LIMITS) {
    if (has && view === "history") drawPast(part(row, limit.key, () => makePast(limit)), a, limit);
    else if (has) drawLimit(part(row, limit.key, () => makeLimit(limit)), a, limit);
    else row.querySelector(`[data-part="${limit.key}"]`)?.remove();
  }
  drawMore(row, a);

  const failed = a.status === "refresh_failed";
  row.querySelector(`[data-part="${has ? "empty" : "failed"}"]`)?.remove();
  if (has && !failed) {
    row.querySelector('[data-part="failed"]')?.remove();
    return;
  }
  const note = part(row, has ? "failed" : "empty", () => el("p", has ? "failed" : "empty"));
  if (note.dataset.state === a.status && note.title === (a.error ?? "")) return;
  note.dataset.state = a.status;
  note.title = a.error ?? "";
  if (failed) {
    note.textContent = has ? "Refresh failed" : "Probably signed out";
  } else {
    note.textContent = "No numbers yet";
  }
}

// What only some accounts have, on a line under the blocks: other limits, and
// paid usage.
function drawMore(row, a) {
  const items = view === "history" ? [] : (a.other_limits ?? []).map((l) => {
    const percent = l.used_percent, left = leftOf(l);
    const group = { session: "session", weekly: "week" }[l.group];
    return {
      name: group ? `${l.name}, ${group}` : l.name,
      level: percent === null ? "unknown" : severity(percent, l.severity),
      percent,
      text: percent === null ? "Has reset" : `${Math.round(percent)}%`,
      note: left === null ? "" : `Resets in ${duration(left)}`,
    };
  });
  const paid = a.extra_usage;
  if (view !== "history" && paid) {
    items.push({
      name: "Extra usage",
      level: paid.limit_reached ? "critical" : "",
      percent: paid.monthly_limit ? (100 * paid.used) / paid.monthly_limit : null,
      text: paid.monthly_limit === null ? `${money(paid.used, paid.currency)} spent` : `${money(paid.used, paid.currency)} of ${money(paid.monthly_limit, paid.currency)}`,
      note: paid.limit_reached ? "Limit reached" : "",
    });
  }
  if (!items.length) { row.querySelector('[data-part="more"]')?.remove(); return; }
  const box = part(row, "more", () => el("div", "more"));
  const state = JSON.stringify(items);
  if (box.dataset.state === state) return;
  box.dataset.state = state;
  box.replaceChildren(...items.map((i) => {
    const n = el("div", `mini ${i.level}`);
    n.append(el("span", "", i.name));
    if (i.percent !== null) {
      const meter = el("div", "meter"), bar = el("div", "bar");
      bar.style.width = `${Math.min(100, i.percent)}%`;
      meter.append(bar);
      n.append(meter);
    }
    n.append(el("b", "", i.text));
    if (i.note) n.append(el("span", "muted", i.note));
    return n;
  }));
}

function money(amount, currency) {
  try {
    return amount.toLocaleString([], { style: "currency", currency });
  } catch {
    return amount.toFixed(2); // no currency, or one the browser does not know
  }
}

function makeLimit(limit) {
  const n = el("div", "limit");
  const about = el("div", "about");
  const line = el("div", "line");
  line.append(el("h3", "", limit.name), el("span", "resets"));
  about.append(el("div", "state"), line);
  const meter = el("div", "meter");
  meter.setAttribute("role", "meter");
  meter.setAttribute("aria-valuemin", "0");
  meter.setAttribute("aria-valuemax", "100");
  meter.append(el("div", "bar"), el("div", "pace"));
  n.append(meter, el("div", "value"), about);
  return n;
}

function drawLimit(n, a, limit) {
  const data = a[limit.key];
  const percent = used(a, limit.key);
  const left = timeLeft(a, limit.key);
  const level = percent === null ? "unknown" : severity(percent, data.severity);
  const length = data?.started_at ? new Date(data.resets_at) - new Date(data.started_at) : limit.length;
  n.className = `limit ${level}`;

  const out = runsOutIn(exact(data), left, length, paces[a.profile]?.[limit.key]);
  const soon = out !== null && out < length / 5;
  const value = percent === null ? "–" : `${Math.round(percent)}`;
  if (n.dataset.value !== value) {
    n.dataset.value = value;
    n.querySelector(".value").replaceChildren(value, ...(percent === null ? [] : [el("small", "", "%")]));
  }

  let resets = "";
  if (percent === null) resets = data?.resets_at ? "Has reset" : "Not reported";
  else if (left !== null) resets = `Resets in ${duration(left)}`;

  // The large text is only for what the color and the number do not say: when
  // a used-up limit comes back, or when one is about to run out.
  let large = soon ? `Out in ~${duration(out)}` : "";
  let small = resets;
  const back = percent !== null && full(data) && left !== null;
  if (back) [large, small] = [resets, paying(a) ? "On extra usage" : ""];
  else if (percent !== null && full(data)) large = paying(a) ? "On extra usage" : "Used up";
  const state = n.querySelector(".state");
  setText(state, large);
  state.hidden = !large;
  state.classList.toggle("back", back);
  setText(n.querySelector(".resets"), small);

  const meter = n.querySelector(".meter");
  meter.setAttribute("aria-label", `${a.profile} ${limit.name.toLowerCase()} limit used`);
  if (percent === null) meter.removeAttribute("aria-valuenow");
  else meter.setAttribute("aria-valuenow", String(Math.round(percent)));
  n.querySelector(".bar").style.width = `${Math.min(100, percent ?? 0)}%`;

  const pace = n.querySelector(".pace");
  const passed = left === null ? null : Math.min(100, Math.max(0, 100 * (1 - left / length)));
  pace.hidden = passed === null || percent === null;
  if (!pace.hidden) pace.style.left = `${passed}%`;
  const text = pace.hidden ? resets : [
    `${Math.round(percent)}% used, ${Math.round(passed)}% of the time passed`,
    out === null ? "" : `At this pace, runs out in ${duration(out)}`,
    `Resets ${clock(new Date(data.resets_at))}`,
    limit.key === "week" && a.week_by_product?.length > 1
      ? `Used by ${a.week_by_product.map((s) => `${s.name} ${Math.round(s.percent)}%`).join(", ")}` : "",
  ].filter(Boolean).join("\n");
  n.title = text;
  meter.setAttribute("aria-valuetext", text);
}

// The account to use now, or the first to come back when every one is used up.
function pick(list) {
  const known = list.filter((a) => room(a) !== null);
  if (known.length < 2) return null;
  const best = known.reduce((x, y) => (room(y) > room(x) ? y : x));
  if (room(best) > 0) return { profile: best.profile, badge: "Most room" };
  // Usable again once every limit it has used up resets.
  const wait = (a) => Math.max(...blocking(a).map((w) => (full(w) ? leftOf(w) ?? Infinity : 0)));
  const first = known.reduce((x, y) => (wait(y) < wait(x) ? y : x));
  return { profile: first.profile, badge: "Back first" };
}

function drawNotice(list) {
  let text = "";
  if (!accounts.length) text = "No accounts yet. Add one with claude-profile add <name>.";
  else if (!shown().length) text = "Every account is hidden. Choose which to show in Settings.";
  else if (!list.length) text = "No data for these accounts yet.";
  $("notice").hidden = !text;
  setText($("notice"), text);
}

// ---- history -------------------------------------------------------------

const SVG = "http://www.w3.org/2000/svg";
const FIELDS = { session: ["s", "sr", "sp"], week: ["w", "wr", "wp"] };

function svg(tag, attributes) {
  const node = document.createElementNS(SVG, tag);
  for (const [k, v] of Object.entries(attributes)) node.setAttribute(k, v);
  return node;
}

function makePast(limit) {
  const n = el("div", "past");
  const top = el("div", "past-top");
  top.append(el("h3", "", limit.name), el("span", "resets"));
  const plot = svg("svg", { viewBox: "0 0 1000 100", preserveAspectRatio: "none", role: "img", tabindex: "0" });
  const frame = el("div", "plot");
  frame.append(plot, el("div", "cursor"), el("div", "dot"));
  frame.lastChild.hidden = frame.children[1].hidden = true;
  n.append(top, frame);
  const at = (x) => showReading(n, x);
  frame.addEventListener("pointermove", (e) => {
    const box = frame.getBoundingClientRect();
    at((e.clientX - box.left) / box.width);
  });
  frame.addEventListener("pointerleave", () => at(null));
  plot.addEventListener("blur", () => at(null));
  plot.addEventListener("keydown", (e) => {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
    if (!step || !n.points?.length) return;
    e.preventDefault();
    const i = Math.min(n.points.length - 1, Math.max(0, (n.index ?? n.points.length) + step));
    at(n.points[i].x);
  });
  return n;
}

// One line per window. Between the last reading of one and the first of the
// next nothing is known, so nothing is drawn.
function drawPast(n, a, limit) {
  const [value, reset, precise] = FIELDS[limit.key];
  const span = settings.days * 24 * HOUR, start = Date.now() - span;
  n.points = (past[a.profile] ?? []).filter((r) => r[value] != null)
    .map((r) => ({ at: r.t * 1000, x: (r.t * 1000 - start) / span, y: Math.min(100, r[precise] ?? r[value]), shown: Math.min(100, r[value]), reset: r[reset] ?? 0 }))
    .filter((p) => p.x >= 0 && p.x <= 1);
  const windows = [];
  for (const p of n.points) {
    const last = windows.at(-1)?.at(-1);
    if (last && Math.abs(last.reset - p.reset) < 300) windows.at(-1).push(p);
    else windows.push([p]);
  }
  const plot = n.querySelector("svg");
  const lines = [50, 100].map((y) => svg("path", { class: "grid", d: `M0 ${100 - y}H1000` }));
  for (const w of windows) {
    const xy = w.map((p) => `${(p.x * 1000).toFixed(1)} ${(100 - p.y).toFixed(1)}`);
    if (w.length === 1) xy.push(xy[0]); // a round cap makes it a dot
    lines.push(svg("path", { class: "area", d: `M${(w[0].x * 1000).toFixed(1)} 100L${xy.join("L")}V100Z` }),
      svg("path", { class: "line", d: `M${xy.join("L")}` }));
  }
  plot.replaceChildren(...lines);
  const peak = n.points.length ? `Peak ${Math.round(Math.max(...n.points.map((p) => p.shown)))}%` : "No readings yet";
  setText(n.querySelector(".resets"), peak);
  plot.setAttribute("aria-label", `${a.profile} ${limit.name.toLowerCase()} limit, last ${settings.days} days. ${peak}`);
}

function showReading(n, x) {
  const [cursor, dot] = [n.querySelector(".cursor"), n.querySelector(".dot")];
  const tip = $("tip");
  const none = x === null || !n.points?.length;
  cursor.hidden = dot.hidden = tip.hidden = none;
  if (none) { n.index = undefined; return; }
  n.index = n.points.reduce((best, p, i) => (Math.abs(p.x - x) < Math.abs(n.points[best].x - x) ? i : best), 0);
  const p = n.points[n.index];
  cursor.style.left = dot.style.left = `${p.x * 100}%`;
  dot.style.top = `${100 - p.y}%`;
  const when = new Date(p.at);
  const day = when.toLocaleDateString([], { weekday: "short", day: "numeric", month: "short" });
  tip.textContent = `${Math.round(p.shown)}%  ${day}, ${when.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" })}`;
  const box = n.querySelector(".plot").getBoundingClientRect();
  const left = box.left + p.x * box.width;
  tip.style.top = `${box.top - 8}px`;
  tip.style.left = `${Math.min(innerWidth - tip.offsetWidth / 2 - 8, Math.max(tip.offsetWidth / 2 + 8, left))}px`;
}

async function loadPast() {
  const response = await fetch(`/api/usage/history?days=${settings.days}`);
  if (!response.ok) throw new Error((await response.text()).trim());
  past = await response.json();
}

function drawView() {
  for (const b of $("views").children) b.setAttribute("aria-pressed", String(b.dataset.view === view));
  for (const b of $("ranges").children) b.setAttribute("aria-pressed", String(Number(b.dataset.days) === settings.days));
  $("ranges").hidden = view !== "history";
}

async function setView(next) {
  if (next !== view) {
    for (const row of rows.values()) row.remove(); // the two views share no parts
    rows.clear();
    $("tip").hidden = true;
  }
  view = next;
  if (!monitoring) history.replaceState(null, "", viewPath());
  drawView();
  if (view === "history") {
    try { await loadPast(); } catch (e) { problem(e.message); }
  }
  draw();
}

const viewPath = () => (view === "history" ? "/usage/history" : "/usage");

// ---- monitor -------------------------------------------------------------

// The accounts and nothing else, sized to be read from across a room. Its
// address opens it directly, but only a click or a key may fill the screen.
let monitoring = false;
let awake = null;
let idleTimer;

function setMonitor(on) {
  monitoring = on;
  document.documentElement.classList.toggle("monitor", on);
  history.replaceState(null, "", on ? "/monitor" : viewPath());
  $("tip").hidden = true;
  if (!on && document.fullscreenElement) document.exitFullscreen();
  keepAwake();
  showPointer();
}

function fillScreen() {
  document.documentElement.requestFullscreen?.().catch(() => { /* refused: the page still fills its window */ });
}

// Browsers let go of this whenever the page is hidden.
async function keepAwake() {
  if (monitoring && !document.hidden) {
    try { awake ??= await navigator.wakeLock.request("screen"); } catch { return; }
    awake.addEventListener("release", () => { awake = null; });
    if (!monitoring) awake.release();
  } else {
    awake?.release();
  }
}

function showPointer() {
  document.documentElement.classList.remove("still");
  clearTimeout(idleTimer);
  if (monitoring) idleTimer = setTimeout(() => document.documentElement.classList.add("still"), 2500);
}

$("enter-monitor").addEventListener("click", () => { setMonitor(true); fillScreen(); });
$("exit-monitor").addEventListener("click", () => setMonitor(false));
document.addEventListener("pointermove", showPointer);
document.addEventListener("visibilitychange", keepAwake);
// Esc leaves full screen without the page seeing the key.
document.addEventListener("fullscreenchange", () => { if (!document.fullscreenElement && monitoring) setMonitor(false); });
document.addEventListener("keydown", (e) => {
  if (!monitoring || e.ctrlKey || e.metaKey || e.altKey) return;
  if (e.key === "Escape") setMonitor(false);
  else if (e.key === "f" || e.key === "F") fillScreen();
});

// ---- notifications -------------------------------------------------------

const over = new Set(); // "profile/limit" pairs past the threshold
let primed = false; // what was already over when the page opened is not news

function checkAlerts() {
  if (!settings.alert) { over.clear(); primed = false; return; }
  for (const a of shown()) {
    const others = (a.other_limits ?? []).map((l) => ({ key: `${l.group}/${l.name}`, name: l.name, data: l }));
    for (const limit of [...LIMITS.map((l) => ({ ...l, data: a[l.key] })), ...others]) {
      const id = `${a.profile}/${limit.key}`;
      const data = limit.data;
      const percent = data?.used_percent ?? null;
      if (percent !== null && percent >= settings.alert) {
        if (!over.has(id) && primed) notify(id, `${a.profile}: ${Math.round(percent)}% of ${limit.name.toLowerCase()} used`);
        over.add(id);
      } else if (over.has(id) && data && (percent !== null || data.resets_at)) {
        over.delete(id);
        notify(id, `${a.profile}: ${limit.name.toLowerCase()} limit has reset`);
      }
    }
  }
  primed = true;
}

function notify(tag, text) {
  if (window.Notification?.permission === "granted") new Notification(text, { tag });
}

async function setAlert(value) {
  let note = "Only while this page is open.";
  if (value) {
    const answer = window.Notification ? await Notification.requestPermission() : "denied";
    if (answer !== "granted") {
      value = 0;
      note = "Blocked by your browser. Allow notifications for this page, then choose again.";
    }
  }
  settings.alert = value;
  $("alert").value = String(value);
  $("alert-note").textContent = note;
  over.clear();
  primed = false;
  saveSettings();
  checkAlerts();
}

// ---- data ----------------------------------------------------------------

function problem(text) {
  $("problem").hidden = !text;
  setText($("problem"), text ?? "");
}

async function load(url, options) {
  const before = saves;
  let response;
  try {
    response = await fetch(url, options);
  } catch {
    throw new Error("Dashboard stopped");
  }
  if (!response.ok) throw new Error((await response.text()).trim());
  const doc = await response.json();
  accounts = doc.accounts;
  paces = doc.pace;
  if (!saving && saves === before) adoptSettings(doc.settings);
  $("brand").title = doc.version;
  if (view === "history") await loadPast();
  problem(null);
  draw();
  checkAlerts();
}

async function poll() {
  if (refreshing) return;
  try { await load("/api/usage"); } catch (e) { problem(e.message); }
}

async function refresh(list) {
  const names = list.map((a) => a.profile);
  if (refreshing || !names.length) return;
  refreshing = true;
  lastAuto = Date.now();
  $("refresh").disabled = true;
  $("refresh").classList.add("busy");
  try {
    const query = new URLSearchParams(names.map((n) => ["profile", n]));
    await load(`/api/usage/refresh?${query}`, { method: "POST", headers: { "X-Claude-Profile": "1" } });
  } catch (e) {
    problem(e.message);
  } finally {
    refreshing = false;
    $("refresh").disabled = false;
    $("refresh").classList.remove("busy");
  }
}

const hasReset = (a) => [a.session, a.week, ...(a.other_limits ?? [])].some((w) => w?.resets_at && w.used_percent === null);

// Used up until a known time: asking again before then would say the same,
// unless paid usage goes on.
const usedUp = (a) => !paying(a) && !hasReset(a) && blocking(a).some((w) => full(w) && leftOf(w) !== null);

// Out of date for the chosen interval, or showing a window that has since
// reset. Failed accounts do not count, or a signed-out one would keep this true.
const stale = (a, ms) => !a.fetched_at || ageMs(a) >= ms || hasReset(a);
const outdated = (a) => a.status !== "refresh_failed" && stale(a, settings.auto * 60e3);

// What to ask about once one is out of date: also those that nearly are, so
// they stay together, and failed ones, which may have been signed in since.
const due = (a) => a.status === "refresh_failed" || stale(a, settings.auto * 60e3 * 0.8);

async function tick() {
  await poll();
  if (!settings.auto) return;
  // Nobody is looking and nobody asked to be told: wait until the tab is back.
  if (document.hidden && !settings.alert) return;
  // Measured against the clock: a background tab's timers are held back.
  const since = Date.now() - lastAuto;
  const open = shown().filter((a) => !usedUp(a));
  if (since >= 60e3 && open.some(outdated)) refresh(open.filter(due));
}

// ---- controls ------------------------------------------------------------

const systemDark = matchMedia("(prefers-color-scheme: dark)");

// Choosing what the system already uses goes back to following it.
function switchTheme() {
  const dark = settings.theme === "auto" ? systemDark.matches : settings.theme === "dark";
  settings.theme = !dark === systemDark.matches ? "auto" : dark ? "light" : "dark";
  saveSettings();
  applyTheme();
}

function applyTheme() {
  if (settings.theme === "auto") delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = settings.theme;
  $("theme-choice").value = settings.theme;
  // The styles are the files in ui/blocks; a saved one may be gone since.
  const styles = [...$("blocks").options].map((o) => o.value);
  const blocks = styles.includes(settings.blocks) ? settings.blocks : DEFAULTS.blocks;
  document.documentElement.dataset.blocks = blocks;
  $("blocks").value = blocks;
}

function drawVisible() {
  $("visible").replaceChildren(...accounts.map((a) => {
    const box = el("input");
    box.type = "checkbox";
    box.checked = !settings.hidden.includes(a.profile);
    box.addEventListener("change", () => {
      settings.hidden = settings.hidden.filter((n) => n !== a.profile);
      if (!box.checked) settings.hidden.push(a.profile);
      saveSettings();
      draw();
    });
    const label = el("label");
    label.append(box, a.profile);
    return label;
  }));
}

function bind(id, onChange, parse = String) {
  $(id).value = String(settings[id]);
  $(id).addEventListener("change", (e) => {
    settings[id] = parse(e.target.value);
    saveSettings();
    onChange();
  });
}

applyTheme();
bind("auto", tick, Number);
bind("sort", draw);
bind("blocks", applyTheme);
$("blank").checked = settings.blank;
$("blank").addEventListener("change", (e) => { settings.blank = e.target.checked; saveSettings(); draw(); });
$("theme").addEventListener("click", switchTheme);
$("theme-choice").addEventListener("change", (e) => { settings.theme = e.target.value; saveSettings(); applyTheme(); });

const tabs = [...$("tabs").children];
function openTab(tab) {
  for (const t of tabs) {
    t.setAttribute("aria-selected", String(t === tab));
    t.tabIndex = t === tab ? 0 : -1;
    $(t.getAttribute("aria-controls")).hidden = t !== tab;
  }
}
tabs.forEach((tab, i) => {
  tab.addEventListener("click", () => openTab(tab));
  tab.addEventListener("keydown", (e) => {
    const step = { ArrowUp: -1, ArrowLeft: -1, ArrowDown: 1, ArrowRight: 1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const next = tabs[(i + step + tabs.length) % tabs.length];
    openTab(next);
    next.focus();
  });
});
$("alert").value = String(settings.alert);
$("alert").addEventListener("change", (e) => setAlert(Number(e.target.value)));
$("refresh").addEventListener("click", () => refresh(shown()));
for (const b of $("views").children) b.addEventListener("click", () => setView(b.dataset.view));
for (const b of $("ranges").children) b.addEventListener("click", () => { settings.days = Number(b.dataset.days); saveSettings(); setView("history"); });
drawView();
$("open-settings").addEventListener("click", () => { drawVisible(); openTab(tabs[0]); $("settings").showModal(); });

// A click on the backdrop lands on the dialog itself.
$("settings").addEventListener("click", (e) => { if (e.target === $("settings")) $("settings").close(); });
document.addEventListener("visibilitychange", () => { if (!document.hidden) tick(); });

if (location.pathname === "/monitor") setMonitor(true);
new EventSource("/api/events"); // tells the server a page is open
tick();
setInterval(tick, POLL_MS);
