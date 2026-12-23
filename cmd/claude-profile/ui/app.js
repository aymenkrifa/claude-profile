"use strict";

const POLL_MS = 5000; // rereads the cache on disk; starts nothing
const HOUR = 3600e3;
const LIMITS = [
  { key: "session", name: "Session", length: 5 * HOUR },
  { key: "week", name: "Week", length: 7 * 24 * HOUR },
];
const DEFAULTS = { auto: 5, sort: "room", alert: 0, theme: "auto", hidden: [], class: "" };

const $ = (id) => document.getElementById(id);
const settings = loadSettings();
let accounts = [];
let refreshing = false;
let lastAuto = 0; // when a refresh last started; 0 lets opening the page start one

function loadSettings() {
  try {
    return { ...structuredClone(DEFAULTS), ...JSON.parse(localStorage.getItem("settings")) };
  } catch {
    return structuredClone(DEFAULTS);
  }
}

function saveSettings() {
  // Only what was changed, so a better default still reaches everyone else.
  const changed = Object.entries(settings).filter(([k, v]) => JSON.stringify(v) !== JSON.stringify(DEFAULTS[k]));
  try { localStorage.setItem("settings", JSON.stringify(Object.fromEntries(changed))); } catch { /* private window */ }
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
  return shown().filter((a) => !only || a.class === only);
};

// ---- numbers -------------------------------------------------------------

const used = (a, key) => a[key]?.used_percent ?? null;

// What an account can still take is set by whichever limit is closest. Null
// when either is unknown: guessing would recommend a signed-out account.
function room(a) {
  const known = LIMITS.map((l) => used(a, l.key));
  return known.includes(null) ? null : Math.max(0, 100 - Math.max(...known));
}

function severity(percent) {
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

function timeLeft(a, key) {
  return a[key]?.resets_in_seconds != null ? new Date(a[key].resets_at) - Date.now() : null;
}

// When the limit runs out if the rest of the window goes like the part so far.
// Null when it lasts or nearly does, or too little has passed to say.
function runsOutIn(percent, left, length) {
  const passed = length - left;
  if (percent === null || left === null || percent <= 0 || percent >= 100 || passed < length / 10) return null;
  const ms = (100 - percent) * (passed / percent);
  return ms < left * 0.8 ? ms : null;
}

function sorted(list) {
  const by = {
    name: () => 0,
    room: (a, b) => (room(b) ?? -1) - (room(a) ?? -1),
    reset: (a, b) => resetTime(a) - resetTime(b),
  }[settings.sort] ?? (() => 0);
  // Accounts with nothing to show go last, whatever the order.
  const blank = (a) => (a.session || a.week ? 0 : 1);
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
  list.forEach((a, i) => {
    if (!rows.has(a.profile)) rows.set(a.profile, el("article", "account"));
    const row = rows.get(a.profile);
    if (box.children[i] !== row) box.insertBefore(row, box.children[i] ?? null);
    drawAccount(row, a);
  });
  $("card").hidden = !list.length;
  $("heads").hidden = !list.some((a) => a.session || a.week);
  drawHeadline(list);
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
  setText($("updated"), ages.length ? `Updated ${ago(Math.min(...ages))}` : "");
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

function drawAccount(row, a) {
  const who = part(row, "who", () => {
    const n = el("div", "who");
    n.append(el("h2"), el("p"));
    return n;
  });
  setText(who.children[0], a.profile);
  // The header says how fresh the page is; a row speaks up only when it lags.
  setText(who.children[1], a.fetched_at && ageMs(a) > 20 * 60e3 ? `Updated ${ago(ageMs(a))}` : "");

  const has = Boolean(a.session || a.week);
  for (const limit of LIMITS) {
    if (has) drawLimit(part(row, limit.key, () => makeLimit(limit)), a, limit);
    else row.querySelector(`[data-part="${limit.key}"]`)?.remove();
  }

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

function makeLimit(limit) {
  const n = el("div", "limit");
  const top = el("div", "limit-top");
  top.append(el("h3", "", limit.name), el("span", "resets"), el("span", "state"), el("span", "value"));
  const meter = el("div", "meter");
  meter.setAttribute("role", "meter");
  meter.setAttribute("aria-valuemin", "0");
  meter.setAttribute("aria-valuemax", "100");
  meter.append(el("div", "bar"), el("div", "pace"));
  n.append(top, meter);
  return n;
}

function drawLimit(n, a, limit) {
  const data = a[limit.key];
  const percent = used(a, limit.key);
  const left = timeLeft(a, limit.key);
  const level = percent === null ? "unknown" : severity(percent);
  n.className = `limit ${level}`;

  // One remark at most: the forecast if it is close, else the level.
  const out = runsOutIn(percent, left, limit.length);
  const soon = out !== null && out < limit.length / 5;
  const state = n.querySelector(".state");
  state.hidden = !soon && level !== "warning" && level !== "critical";
  setText(state, percent >= 100 ? "Used up" : soon ? `Out in ~${duration(out)}` : level === "critical" ? "Nearly out" : "Low");
  const value = percent === null ? "–" : `${Math.round(percent)}`;
  if (n.dataset.value !== value) {
    n.dataset.value = value;
    n.querySelector(".value").replaceChildren(value, ...(percent === null ? [] : [el("small", "", "%")]));
  }

  let resets = "";
  if (percent === null) resets = data?.resets_at ? "Has reset" : "Not reported";
  else if (left !== null) resets = `Resets in ${duration(left)}`;
  setText(n.querySelector(".resets"), resets);

  const meter = n.querySelector(".meter");
  meter.setAttribute("aria-label", `${a.profile} ${limit.name.toLowerCase()} limit used`);
  if (percent === null) meter.removeAttribute("aria-valuenow");
  else meter.setAttribute("aria-valuenow", String(Math.round(percent)));
  n.querySelector(".bar").style.width = `${Math.min(100, percent ?? 0)}%`;

  const pace = n.querySelector(".pace");
  const passed = left === null ? null : Math.min(100, Math.max(0, 100 * (1 - left / limit.length)));
  pace.hidden = passed === null || percent === null;
  if (!pace.hidden) pace.style.left = `${passed}%`;
  const text = pace.hidden ? resets : [
    `${Math.round(percent)}% used, ${Math.round(passed)}% of the time passed`,
    out === null ? "" : `At this pace, runs out in ${duration(out)}`,
    `Resets ${clock(new Date(data.resets_at))}`,
  ].filter(Boolean).join("\n");
  n.title = text;
  meter.setAttribute("aria-valuetext", text);
}

function drawHeadline(list) {
  const known = list.filter((a) => room(a) !== null).sort((a, b) => room(b) - room(a));
  let head = "Usage", sub = "";
  if (!accounts.length) sub = "No accounts yet. Add one with claude-profile add <name>.";
  else if (!shown().length) sub = "Every account is hidden. Choose which to show in Settings.";
  else if (!known.length) sub = "No current numbers. Refresh to fetch them.";
  else if (room(known[0]) === 0) {
    head = "Every account is at a limit";
    // An account is usable again once every limit it has used up resets.
    const free = known.map((a) => ({ a, ms: Math.max(...LIMITS.map((l) => used(a, l.key) >= 100 ? timeLeft(a, l.key) ?? Infinity : 0)) }))
      .sort((x, y) => x.ms - y.ms)[0];
    if (Number.isFinite(free.ms)) sub = `${free.a.profile} frees up first, in ${duration(free.ms)}`;
  } else {
    const best = known[0];
    head = known.length === 1 ? `${best.profile} has room` : `${best.profile} has the most room`;
    if (room(best) < 10) head = `${best.profile} has the most room, but not much`;
  }
  setText($("headline"), head);
  setText($("subline"), sub);
  $("subline").hidden = !sub;
  document.title = head === "Usage" ? "Usage · claude-profile" : `${head} · claude-profile`;
}

// ---- notifications -------------------------------------------------------

const over = new Set(); // "profile/limit" pairs past the threshold
let primed = false; // what was already over when the page opened is not news

function checkAlerts() {
  if (!settings.alert) { over.clear(); primed = false; return; }
  for (const a of shown()) {
    for (const limit of LIMITS) {
      const id = `${a.profile}/${limit.key}`;
      const percent = used(a, limit.key);
      const data = a[limit.key];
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
  let response;
  try {
    response = await fetch(url, options);
  } catch {
    throw new Error("Dashboard stopped. Restart it: claude-profile ui");
  }
  if (!response.ok) throw new Error((await response.text()).trim());
  const doc = await response.json();
  accounts = doc.accounts;
  $("brand").title = doc.version;
  problem(null);
  draw();
  checkAlerts();
}

async function poll() {
  if (refreshing) return;
  try { await load("api/usage"); } catch (e) { problem(e.message); }
}

async function refresh() {
  const names = shown().map((a) => a.profile);
  if (refreshing || !names.length) return;
  refreshing = true;
  lastAuto = Date.now();
  $("refresh").disabled = true;
  $("refresh").textContent = "Refreshing…";
  try {
    const query = new URLSearchParams(names.map((n) => ["profile", n]));
    await load(`api/usage/refresh?${query}`, { method: "POST", headers: { "X-Claude-Profile": "1" } });
  } catch (e) {
    problem(e.message);
  } finally {
    refreshing = false;
    $("refresh").disabled = false;
    $("refresh").textContent = "Refresh";
  }
}

// Out of date for the chosen interval, or showing a window that has since
// reset. Failed accounts do not count, or a signed-out one would keep this true.
function outdated() {
  return shown().some((a) => a.status !== "refresh_failed" &&
    (!a.fetched_at || ageMs(a) >= settings.auto * 60e3 || LIMITS.some((l) => a[l.key]?.resets_at && used(a, l.key) === null)));
}

async function tick() {
  await poll();
  if (!settings.auto) return;
  // Nobody is looking and nobody asked to be told: wait until the tab is back.
  if (document.hidden && !settings.alert) return;
  // Measured against the clock: a background tab's timers are held back.
  const since = Date.now() - lastAuto;
  if (since >= 60e3 && outdated()) refresh();
}

// ---- controls ------------------------------------------------------------

function applyTheme() {
  if (settings.theme === "auto") delete document.documentElement.dataset.theme;
  else document.documentElement.dataset.theme = settings.theme;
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
bind("theme", applyTheme);
$("alert").value = String(settings.alert);
$("alert").addEventListener("change", (e) => setAlert(Number(e.target.value)));
$("refresh").addEventListener("click", refresh);
$("open-settings").addEventListener("click", () => { drawVisible(); $("settings").showModal(); });

// A click on the backdrop lands on the dialog itself.
$("settings").addEventListener("click", (e) => { if (e.target === $("settings")) $("settings").close(); });
document.addEventListener("visibilitychange", () => { if (!document.hidden) tick(); });

tick();
setInterval(tick, POLL_MS);
