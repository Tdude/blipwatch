"use strict";
// "/?embed=1": a bare map for a frame on another site. The panel, zoom buttons and legend are hidden by the
// stylesheet and the map takes no clicks, so the framing page can make the whole preview one link.
if (new URLSearchParams(location.search).get("embed") === "1") document.documentElement.classList.add("embed");
// blipwatch page: draws the live picture on a canvas and edits the rules. No libraries, no build step.
// Names and labels come from outside (the feed, the rules file): they are only ever set with textContent.

const POLL_MS = 3000;
const QUIET_SECONDS = 600; // drawn hollow when no position for this long
const TRAIL_POINTS = 60;
let home = { lon: 18, lat: 62.5, span: 34 }; // replaced by the server's region; span = degrees of longitude on screen
const KNOT_KMH = 1.852;

const $ = (id) => document.getElementById(id);
const canvas = $("map");
const ctx = canvas.getContext("2d");
const css = getComputedStyle(document.documentElement);
const color = (name) => css.getPropertyValue(name).trim();
const COLORS = { coast: color("--coast"), blip: color("--blip"), odd: color("--odd"), text: color("--ink"),
                 plane: color("--plane") };
const visible = (blip) => (blip.domain === "plane" ? Flow.shown.planes : Flow.shown.ships);

let view = { lon: home.lon, lat: home.lat, scale: 30 };
let coast = [];
let blips = [];
let rules = [];
let serverTime = Date.now() / 1000;
let selectedId = null;
let oddSignature = null; // the odd list is rebuilt only when its content changes, so it stays clickable
const trails = new Map();

// ---- projection (Mercator, in degrees) ----
const rad = (d) => d * Math.PI / 180;
const deg = (r) => r * 180 / Math.PI;
const merc = (lat) => deg(Math.log(Math.tan(Math.PI / 4 + rad(lat) / 2)));
const unmerc = (m) => deg(2 * Math.atan(Math.exp(rad(m))) - Math.PI / 2);
const size = () => ({ w: canvas.clientWidth, h: canvas.clientHeight });
const toScreen = (lon, lat) => {
  const { w, h } = size();
  return [(lon - view.lon) * view.scale + w / 2, (merc(view.lat) - merc(lat)) * view.scale + h / 2];
};
const toWorld = (x, y) => {
  const { w, h } = size();
  return [(x - w / 2) / view.scale + view.lon, unmerc(merc(view.lat) - (y - h / 2) / view.scale)];
};
const viewArea = () => {
  const { w, h } = size();
  const [west, north] = toWorld(0, 0);
  const [east, south] = toWorld(w, h);
  const r = (v) => Math.round(v * 1000) / 1000;
  return { south: r(south), west: r(west), north: r(north), east: r(east) };
};

// ---- drawing ----
function resize() {
  const ratio = window.devicePixelRatio || 1;
  canvas.width = Math.round(canvas.clientWidth * ratio);
  canvas.height = Math.round(canvas.clientHeight * ratio);
  ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
  Flow.resize();
  draw();
}

function drawLines(lines, style, width, dash = []) {
  ctx.strokeStyle = style;
  ctx.lineWidth = width;
  ctx.setLineDash(dash);
  ctx.beginPath();
  for (const line of lines) {
    line.forEach(([lon, lat], i) => {
      const [x, y] = toScreen(lon, lat);
      if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
    });
  }
  ctx.stroke();
  ctx.setLineDash([]);
}

function drawAreas() {
  for (const rule of rules) {
    if (!rule.enabled || !rule.area) continue;
    const a = rule.area;
    drawLines([[[a.west, a.south], [a.east, a.south], [a.east, a.north], [a.west, a.north], [a.west, a.south]]],
              COLORS.odd, 1.5, [6, 5]);
  }
}

// An aircraft seen from above, nose along the course; a helicopter is a rotor cross in a circle.
function drawPlane(blip, x, y, odd) {
  const s = odd ? 8 : 6;
  ctx.strokeStyle = odd ? COLORS.odd : COLORS.plane;
  ctx.lineWidth = odd ? 2.2 : 1.6;
  ctx.save();
  ctx.translate(x, y);
  ctx.beginPath();
  if (blip.category === "helicopter") {
    ctx.arc(0, 0, s * 0.45, 0, Math.PI * 2);
    ctx.moveTo(-s, -s); ctx.lineTo(s, s);
    ctx.moveTo(s, -s); ctx.lineTo(-s, s);
  } else {
    ctx.rotate(rad(blip.course ?? 0));
    ctx.moveTo(0, -s); ctx.lineTo(0, s); // fuselage
    ctx.moveTo(-s, s * 0.15); ctx.lineTo(0, -s * 0.35); ctx.lineTo(s, s * 0.15); // wings
    ctx.moveTo(-s * 0.45, s); ctx.lineTo(0, s * 0.7); ctx.lineTo(s * 0.45, s); // tail
  }
  ctx.stroke();
  ctx.restore();
}

function drawBlip(blip) {
  if (!visible(blip)) return;
  const [x, y] = toScreen(blip.lon, blip.lat);
  const { w, h } = size();
  if (x < -20 || y < -20 || x > w + 20 || y > h + 20) return;
  const odd = blip.flags.length > 0;
  if (blip.domain === "plane") {
    drawPlane(blip, x, y, odd);
    if (odd) {
      ctx.globalAlpha = 0.35;
      ctx.beginPath();
      ctx.arc(x, y, 13, 0, Math.PI * 2);
      ctx.stroke();
      ctx.globalAlpha = 1;
    }
    return;
  }
  const quiet = serverTime - blip.time > QUIET_SECONDS;
  const moving = blip.speed !== null && blip.speed > 1 && blip.course !== null;
  ctx.fillStyle = odd ? COLORS.odd : COLORS.blip;
  ctx.strokeStyle = odd ? COLORS.odd : COLORS.blip;
  ctx.lineWidth = 1.5;
  ctx.beginPath();
  if (moving) { // a wedge pointing along the course
    const a = rad(blip.course), r = odd ? 8 : 6;
    ctx.moveTo(x + Math.sin(a) * r, y - Math.cos(a) * r);
    ctx.lineTo(x + Math.sin(a + 2.5) * r * 0.7, y - Math.cos(a + 2.5) * r * 0.7);
    ctx.lineTo(x + Math.sin(a - 2.5) * r * 0.7, y - Math.cos(a - 2.5) * r * 0.7);
    ctx.closePath();
  } else {
    ctx.arc(x, y, odd ? 4 : 3, 0, Math.PI * 2);
  }
  if (quiet) ctx.stroke(); else ctx.fill();
  if (odd) {
    ctx.globalAlpha = 0.35;
    ctx.beginPath();
    ctx.arc(x, y, 11, 0, Math.PI * 2);
    ctx.stroke();
    ctx.globalAlpha = 1;
  }
}

function drawSelected() {
  const blip = blips.find((b) => b.id === selectedId);
  if (!blip || !visible(blip)) return;
  const trail = trails.get(blip.id) || [];
  if (trail.length > 1) drawLines([trail], COLORS.text, 1.5);
  const [x, y] = toScreen(blip.lon, blip.lat);
  ctx.strokeStyle = COLORS.text;
  ctx.lineWidth = 2;
  ctx.beginPath();
  ctx.arc(x, y, 15, 0, Math.PI * 2);
  ctx.stroke();
}

function draw() {
  const { w, h } = size();
  ctx.clearRect(0, 0, w, h);
  Flow.drawStatic(ctx);
  drawLines(coast, COLORS.coast, 1);
  drawAreas();
  Paddling.drawSpots(ctx);
  for (const blip of blips) if (blip.flags.length === 0) drawBlip(blip);
  for (const blip of blips) if (blip.flags.length > 0) drawBlip(blip); // odd ones on top
  Encounters.drawLinks(ctx, COLORS.odd);
  Destinations.drawLines(ctx, COLORS.text);
  drawSelected();
}

// ---- map interaction ----
function zoomAt(x, y, factor) {
  const [lon, lat] = toWorld(x, y);
  const scale = Math.min(Math.max(view.scale * factor, 8), 60000);
  const { w, h } = size();
  view = { scale, lon: lon - (x - w / 2) / scale, lat: unmerc(merc(lat) + (y - h / 2) / scale) };
  draw();
}

function goHome() {
  view = { lon: home.lon, lat: home.lat, scale: size().w / home.span };
  draw();
}

function nearest(x, y) {
  let best = null, bestDistance = 14;
  for (const blip of blips) {
    if (!visible(blip)) continue;
    const [bx, by] = toScreen(blip.lon, blip.lat);
    const d = Math.hypot(bx - x, by - y);
    if (d < bestDistance) { best = blip; bestDistance = d; }
  }
  return best;
}

let drag = null;
canvas.addEventListener("pointerdown", (e) => {
  drag = { x: e.clientX, y: e.clientY, moved: false };
  canvas.setPointerCapture(e.pointerId);
  canvas.classList.add("dragging");
});
canvas.addEventListener("pointermove", (e) => {
  if (!drag) return;
  const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
  if (Math.abs(dx) + Math.abs(dy) > 3) drag.moved = true;
  view = { ...view, lon: view.lon - dx / view.scale, lat: unmerc(merc(view.lat) + dy / view.scale) };
  drag = { ...drag, x: e.clientX, y: e.clientY };
  draw();
});
canvas.addEventListener("pointerup", (e) => {
  const wasClick = drag && !drag.moved;
  drag = null;
  canvas.classList.remove("dragging");
  if (!wasClick) return;
  const box = canvas.getBoundingClientRect();
  if (Paddling.click(e.clientX - box.left, e.clientY - box.top)) return;
  const hit = nearest(e.clientX - box.left, e.clientY - box.top);
  select(hit ? hit.id : null);
});
canvas.addEventListener("wheel", (e) => {
  e.preventDefault();
  const box = canvas.getBoundingClientRect();
  zoomAt(e.clientX - box.left, e.clientY - box.top, e.deltaY < 0 ? 1.25 : 0.8);
}, { passive: false });
$("zoom-in").addEventListener("click", () => zoomAt(size().w / 2, size().h / 2, 1.6));
$("zoom-out").addEventListener("click", () => zoomAt(size().w / 2, size().h / 2, 1 / 1.6));
$("zoom-home").addEventListener("click", goHome);
$("sel-ask").addEventListener("click", () => {
  if (selectedId) Reader.explain({ blip: selectedId }, $("sel-reading"));
});
window.addEventListener("resize", resize);

// ---- side panel ----
function el(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function ago(seconds) {
  if (seconds < 90) return `${Math.max(0, Math.round(seconds))} s ago`;
  if (seconds < 5400) return `${Math.round(seconds / 60)} min ago`;
  return `${(seconds / 3600).toFixed(1)} h ago`;
}

const ruleById = (id) => rules.find((r) => r.id === id);

function describe(rule) {
  const who = rule.applies_to === "all" ? "Any blip" : `Any ${rule.applies_to}`;
  const what = {
    faster_than: `faster than ${rule.value} km/h`,
    silent_for: `silent for more than ${rule.value} min`,
    inside: "inside the dashed area",
    outside: "outside the dashed area",
    name_contains: `with “${rule.text}” in its name`,
    meets_another: `close to another at sea for more than ${rule.value} min`,
  }[rule.kind];
  return `${who} ${what}`;
}

function select(id, center = false) {
  if (id !== selectedId) $("sel-reading").hidden = true; // a reading belongs to the blip it was asked about
  selectedId = id;
  const blip = blips.find((b) => b.id === id);
  if (blip && center) view = { ...view, lon: blip.lon, lat: blip.lat };
  renderSelected();
  draw();
}

function renderSelected() {
  const blip = blips.find((b) => b.id === selectedId);
  $("selected").hidden = !blip;
  if (!blip) return;
  $("sel-name").textContent = blip.name;
  const speed = blip.speed === null ? "unknown"
    : `${blip.speed.toFixed(1)} km/h (${(blip.speed / KNOT_KMH).toFixed(1)} knots)`;
  const height = blip.altitude === null ? [] : [["Altitude", `${Math.round(blip.altitude).toLocaleString()} m`]];
  const note = blip.note ? [["Type", blip.note]] : [];
  const status = blip.status ? [["Status", blip.status]] : [];
  const wanted = blip.destination ? [["Headed for", blip.destination + (blip.bound_for ? ` (${blip.bound_for})` : "")]] : [];
  const facts = [["Kind", `${blip.category} (${blip.domain})`], ...note, ...status, ...wanted, ["Speed", speed], ...height,
                 ["Course", blip.course === null ? "unknown" : `${Math.round(blip.course)}°`],
                 ["Position", `${blip.lat.toFixed(4)}, ${blip.lon.toFixed(4)}`],
                 ["Last heard", ago(serverTime - blip.time)], ["Id", blip.id]];
  $("sel-facts").replaceChildren(...facts.flatMap(([k, v]) => [el("dt", k), el("dd", v)]));
  $("sel-flags").replaceChildren(...blip.flags.map((id) => el("li", ruleById(id)?.label ?? id)));
}

function renderOdd() {
  const odd = blips.filter((b) => b.flags.length > 0);
  $("count-all").textContent = blips.length;
  $("count-odd").textContent = odd.length;
  $("odd-empty").hidden = odd.length > 0;
  const signature = JSON.stringify([rules.map((r) => [r.id, r.label, r.enabled]), odd.map((b) => [b.id, b.name, b.flags])]);
  if (signature === oddSignature) return;
  oddSignature = signature;
  const open = new Set([...document.querySelectorAll(".odd-group[open]")].map((d) => d.dataset.rule));
  const groups = rules.filter((r) => r.enabled).map((rule) => {
    const members = odd.filter((b) => b.flags.includes(rule.id)).sort((a, b) => a.name.localeCompare(b.name));
    if (members.length === 0) return null;
    const details = el("details", undefined, "odd-group");
    details.dataset.rule = rule.id;
    details.open = open.has(rule.id);
    const summary = el("summary");
    summary.append(el("b", String(members.length)), ` ${rule.label}`);
    const list = el("ul");
    for (const blip of members) {
      const button = el("button", blip.name, "linklike");
      button.type = "button";
      button.addEventListener("click", () => select(blip.id, true));
      const item = el("li");
      item.append(button);
      list.append(item);
    }
    details.append(summary, list);
    return details;
  }).filter(Boolean);
  $("odd-list").replaceChildren(...groups);
}

function renderRules() {
  const items = rules.map((rule) => {
    const item = el("li", undefined, rule.enabled ? "" : "off");
    const toggle = el("input");
    toggle.type = "checkbox";
    toggle.checked = rule.enabled;
    toggle.setAttribute("aria-label", `Rule on: ${rule.label}`);
    toggle.addEventListener("change", () =>
      saveRules(rules.map((r) => (r.id === rule.id ? { ...r, enabled: toggle.checked } : r))));
    const text = el("div");
    text.append(el("strong", rule.label), describe(rule));
    const remove = el("button", "×");
    remove.type = "button";
    remove.setAttribute("aria-label", `Delete rule: ${rule.label}`);
    remove.addEventListener("click", () => saveRules(rules.filter((r) => r.id !== rule.id)));
    item.append(toggle, text, remove);
    return item;
  });
  $("rule-list").replaceChildren(...items);
}

// ---- rules form ----
function syncForm() {
  const kind = $("f-kind").value;
  $("f-value-row").hidden = !(kind === "faster_than" || kind === "silent_for" || kind === "meets_another");
  $("f-text-row").hidden = kind !== "name_contains";
  $("f-area-row").hidden = !(kind === "inside" || kind === "outside");
}
$("f-kind").addEventListener("change", syncForm);

function ruleFromForm() {
  const kind = $("f-kind").value;
  const label = $("f-label").value.trim();
  const slug = label.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 28) || "rule";
  const rule = { id: `${slug}-${Date.now().toString(36)}`, label, applies_to: $("f-applies").value, kind,
                 enabled: true };
  if (kind === "faster_than" || kind === "silent_for" || kind === "meets_another") {
    return { ...rule, value: Number($("f-value").value) };
  }
  if (kind === "name_contains") return { ...rule, text: $("f-text").value.trim() };
  return { ...rule, area: viewArea() };
}

$("rule-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (await saveRules([...rules, ruleFromForm()])) $("f-label").value = "";
});

async function saveRules(next) {
  $("rule-error").textContent = "";
  try {
    const response = await fetch("api/rules", { method: "PUT", headers: { "Content-Type": "application/json" },
                                                 body: JSON.stringify({ rules: next }) });
    if (!response.ok) {
      const problem = await response.json().catch(() => ({}));
      const first = Array.isArray(problem.detail) ? problem.detail[0]?.msg : null;
      const said = typeof problem.detail === "string" ? problem.detail : null;
      throw new Error(first || said || "The rule could not be saved. Check the values.");
    }
    rules = (await response.json()).rules;
    renderRules();
    await poll();
    return true;
  } catch (error) {
    $("rule-error").textContent = error.message;
    return false;
  }
}

// ---- data ----
function remember(list) {
  const seen = new Set();
  for (const blip of list) {
    seen.add(blip.id);
    const trail = trails.get(blip.id) || [];
    const last = trail[trail.length - 1];
    if (!last || last[0] !== blip.lon || last[1] !== blip.lat) {
      trails.set(blip.id, [...trail, [blip.lon, blip.lat]].slice(-TRAIL_POINTS));
    }
  }
  for (const id of trails.keys()) if (!seen.has(id)) trails.delete(id);
}

let withPlanes = false; // whether this server follows aircraft at all

function setStatus(text, bad = false) {
  $("status").textContent = text;
  $("status").classList.toggle("bad", bad);
}

// Aircraft can be old: their feed allows few questions a day. Say how old, rather than let them look live.
function renderPlanesNote() {
  const times = blips.filter((blip) => blip.domain === "plane").map((blip) => blip.time);
  $("planes-note").hidden = !withPlanes;
  if (!times.length) {
    $("planes-note").textContent = "No aircraft yet: their feed has not answered.";
    return;
  }
  const newest = times.reduce((a, b) => Math.max(a, b)), oldest = times.reduce((a, b) => Math.min(a, b));
  const clock = new Date(newest * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  $("planes-note").textContent = `Aircraft updated ${clock} (${ago(serverTime - newest)}), `
    + `oldest position ${ago(serverTime - oldest)}. Their feed has a daily limit.`;
}

async function poll() {
  try {
    const response = await fetch("api/blips");
    if (!response.ok) throw new Error(`server answered ${response.status}`);
    const data = await response.json();
    blips = data.blips;
    serverTime = data.time;
    remember(blips);
    renderPlanesNote();
    setStatus(`Live · ${new Date(serverTime * 1000).toLocaleTimeString()}`);
    renderOdd();
    renderSelected();
    draw();
  } catch (error) {
    setStatus(`No connection to blipwatch (${error.message})`, true);
  }
}

async function start() {
  resize();
  goHome();
  Flow.start();
  Encounters.start();
  Destinations.start();
  await Account.start();
  try {
    const [coastline, ruleData, about] = await Promise.all(
      ["api/coastline", "api/rules", "api/about"].map((url) => fetch(url).then((r) => {
        if (!r.ok) throw new Error(`${url} answered ${r.status}`);
        return r.json();
      })));
    coast = coastline.lines;
    rules = ruleData.rules;
    home = about.region;
    withPlanes = about.attribution.includes("adsb.lol");
    goHome();
    Paddling.start(about.paddling === true);
    $("f-applies").replaceChildren(...["all", ...ruleData.domains, ...ruleData.categories].map((c) => {
      const option = el("option", c === "all" ? "any blip" : `any ${c}`);
      option.value = c;
      return option;
    }));
    $("attribution").textContent = `${about.attribution} · coastline: Natural Earth`
      + (about.show_military ? " · military shown (admin switch)" : "");
    renderRules();
    syncForm();
  } catch (error) {
    setStatus(`Could not start: ${error.message}`, true);
  }
  await poll();
  setInterval(poll, POLL_MS);
}

start();
