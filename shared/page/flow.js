"use strict";
// Flow layer: lanes as a soft glow, traffic as particles that drift along them leaving a long tail, and
// waiting places (ports, anchorages) as dots. Data: /api/flow, sums per map cell and compass sector.
// Uses the projection helpers defined in app.js (view, size, toScreen, toWorld, merc); call Flow.start() from there.

const Flow = (() => {
  const MIN_LIFE = 90, MAX_LIFE = 260; // frames
  const GROUPS = ["cargo", "tanker", "passenger", "other"]; // the order the server numbers them in
  const STORE = "blipwatch-tails";
  // How the tails look. Sliders are 0–1 (see the Tails model on the server); changed in the page, kept in
  // this browser, and saved to the account when someone is signed in.
  let tails = { by_class: true, cargo: "#141216", tanker: "#ee2a7b", passenger: "#1f6f8f", other: "#8a6a00",
                length: 0.7, speed: 1, opacity: 0.8, width: 1.3, amount: 1600 };
  let defaults = { ...tails };
  const TURN_LIMIT = Math.PI / 3; // a particle follows a lane only if it bends less than this
  const REFRESH_MS = 60000;
  const layer = document.getElementById("flow");
  const fx = layer.getContext("2d");
  const style = getComputedStyle(document.documentElement);
  const INK = style.getPropertyValue("--trail").trim();
  const LANE = style.getPropertyValue("--lane").trim();
  const WAIT = style.getPropertyValue("--wait").trim();
  const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  const shown = { ships: true, planes: true, flow: true, waiting: true };
  let group = "all";
  let cell = [0.02, 0.04];
  let lanes = new Map(); // cell key -> [{dir, speed, n}]
  let totals = []; // [i, j, passages]
  let waiting = []; // [i, j, minutes]
  let maxLane = 1, maxWait = 1;
  let spawn = [], spawnTotal = 0;
  let particles = [];
  let viewKey = "";

  const key = (i, j) => (i + 5000) * 10000 + (j + 5000);
  const cellAt = (lon, lat) => key(Math.floor(lat / cell[0]), Math.floor(lon / cell[1]));
  const turn = (a, b) => Math.abs(Math.atan2(Math.sin(a - b), Math.cos(a - b)));

  function index(data) {
    cell = data.cell;
    lanes = new Map();
    const perCell = new Map();
    for (const [i, j, , n, vx, vy, g] of data.moving) {
      const k = key(i, j);
      const entry = { dir: Math.atan2(vx, vy), speed: Math.hypot(vx, vy), n, i, j, group: g ?? 0 };
      lanes.set(k, [...(lanes.get(k) || []), entry]);
      perCell.set(k, [i, j, (perCell.get(k)?.[2] || 0) + n]);
    }
    totals = [...perCell.values()];
    waiting = data.dwell;
    maxLane = Math.log(1 + Math.max(1, ...totals.map((t) => t[2])));
    maxWait = Math.log(1 + Math.max(1, ...waiting.map((w) => w[2])));
    viewKey = ""; // forces a new spawn list
  }

  function rebuildSpawn() {
    const { w, h } = size();
    spawn = [];
    spawnTotal = 0;
    for (const entries of lanes.values()) {
      for (const entry of entries) {
        const [x, y] = toScreen((entry.j + 0.5) * cell[1], (entry.i + 0.5) * cell[0]);
        if (x < 0 || y < 0 || x > w || y > h) continue;
        spawnTotal += Math.sqrt(entry.n); // square root: quiet lanes still get some particles
        spawn.push([spawnTotal, entry]);
      }
    }
    particles = [];
    fx.clearRect(0, 0, w, h);
  }

  function born() {
    if (spawn.length === 0) return null;
    const pick = Math.random() * spawnTotal;
    let low = 0, high = spawn.length - 1;
    while (low < high) { // binary search in the running totals
      const mid = (low + high) >> 1;
      if (spawn[mid][0] < pick) low = mid + 1; else high = mid;
    }
    const entry = spawn[low][1];
    return { lon: (entry.j + Math.random()) * cell[1], lat: (entry.i + Math.random()) * cell[0],
             dir: entry.dir, speed: entry.speed, group: entry.group, age: 0, life: MIN_LIFE + Math.random() * (MAX_LIFE - MIN_LIFE) };
  }

  // Moves one particle a step along its lane and adds the stroke to its group's list. Null: it left the lanes.
  function advance(p, strokes) {
    const [x0, y0] = toScreen(p.lon, p.lat);
    const bySpeed = Math.min(Math.max(p.speed / 14, 0.5), 3.2); // pixels per frame for this lane's speed
    const step = 1.6 + (bySpeed - 1.6) * tails.speed; // at 0 every tail is equally long, at 1 fast ships stretch
    const x1 = x0 + Math.sin(p.dir) * step, y1 = y0 - Math.cos(p.dir) * step;
    const [lon, lat] = toWorld(x1, y1);
    const options = lanes.get(cellAt(lon, lat)) || [];
    const next = options.reduce((best, o) => (best === null || turn(o.dir, p.dir) < turn(best.dir, p.dir) ? o : best), null);
    if (next === null || turn(next.dir, p.dir) > TURN_LIMIT) return null; // left the lanes
    strokes[tails.by_class ? next.group : 0].push(x0, y0, x1, y1);
    return { ...p, lon, lat, dir: next.dir, speed: next.speed, group: next.group, age: p.age + 1 };
  }

  function frame() {
    const { w, h } = size();
    const current = `${view.lon},${view.lat},${view.scale},${w},${h},${shown.flow}`;
    if (current !== viewKey) {
      viewKey = current;
      rebuildSpawn();
    }
    if (shown.flow && spawn.length > 0) {
      fx.globalCompositeOperation = "destination-out";
      fx.fillStyle = `rgba(0, 0, 0, ${0.2 - tails.length * 0.185})`; // wiped per frame: less means a longer tail
      fx.fillRect(0, 0, w, h);
      fx.globalCompositeOperation = "source-over";
      while (particles.length < tails.amount) {
        const p = born();
        if (p === null) break;
        particles.push(p);
      }
      const strokes = GROUPS.map(() => []);
      particles = particles.slice(0, tails.amount).map((p) => (p.age > p.life ? null : advance(p, strokes))).filter(Boolean);
      fx.lineWidth = tails.width;
      fx.globalAlpha = tails.opacity;
      strokes.forEach((points, g) => {
        if (points.length === 0) return;
        fx.strokeStyle = tails.by_class ? tails[GROUPS[g]] : INK;
        fx.beginPath();
        for (let n = 0; n < points.length; n += 4) {
          fx.moveTo(points[n], points[n + 1]);
          fx.lineTo(points[n + 2], points[n + 3]);
        }
        fx.stroke();
      });
      fx.globalAlpha = 1;
    }
    requestAnimationFrame(frame);
  }

  // Lanes and waiting places, drawn on the main canvas underneath the coastline and the blips.
  function drawStatic(ctx) {
    const { w, h } = size();
    if (shown.flow) {
      const cw = cell[1] * view.scale + 0.6;
      for (const [i, j, n] of totals) {
        const [x, y] = toScreen(j * cell[1], (i + 1) * cell[0]);
        if (x > w || y > h || x + cw < 0) continue;
        const ch = (merc((i + 1) * cell[0]) - merc(i * cell[0])) * view.scale + 0.6;
        if (y + ch < 0) continue;
        ctx.globalAlpha = 0.12 + 0.5 * Math.log(1 + n) / maxLane;
        ctx.fillStyle = LANE;
        ctx.fillRect(x, y, cw, ch);
      }
    }
    if (shown.waiting) {
      ctx.fillStyle = WAIT;
      for (const [i, j, minutes] of waiting) {
        const [x, y] = toScreen((j + 0.5) * cell[1], (i + 0.5) * cell[0]);
        if (x < -10 || y < -10 || x > w + 10 || y > h + 10) continue;
        ctx.globalAlpha = 0.55;
        ctx.beginPath();
        ctx.arc(x, y, 2 + 6 * Math.log(1 + minutes) / maxWait, 0, Math.PI * 2);
        ctx.fill();
      }
    }
    ctx.globalAlpha = 1;
  }

  function resize() {
    const ratio = window.devicePixelRatio || 1;
    layer.width = Math.round(layer.clientWidth * ratio);
    layer.height = Math.round(layer.clientHeight * ratio);
    fx.setTransform(ratio, 0, 0, ratio, 0, 0);
    viewKey = "";
  }

  function caption(data) {
    const note = document.getElementById("flow-note");
    if (!data.since || data.positions === 0) {
      note.textContent = "No flow yet. It builds up while the app runs.";
      return;
    }
    const hours = (data.until - data.since) / 3600;
    const span = hours < 48 ? `${hours.toFixed(1)} hours` : `${(hours / 24).toFixed(1)} days`;
    note.textContent = `From ${data.positions.toLocaleString()} positions over ${span}. Grows while the app runs.`;
  }

  async function load() {
    try {
      const response = await fetch(`api/flow?group=${encodeURIComponent(group)}`);
      if (!response.ok) throw new Error(`server answered ${response.status}`);
      const data = await response.json();
      index(data);
      caption(data);
      draw();
    } catch (error) {
      document.getElementById("flow-note").textContent = `Flow could not be loaded (${error.message}).`;
    }
  }

  function bindControls() {
    for (const name of Object.keys(shown)) {
      document.getElementById(`layer-${name}`).addEventListener("change", (e) => {
        shown[name] = e.target.checked;
        if (!shown.flow) fx.clearRect(0, 0, layer.clientWidth, layer.clientHeight);
        showLegend();
        draw();
      });
    }
    document.getElementById("flow-group").addEventListener("change", (e) => {
      group = e.target.value;
      showLegend();
      load();
    });
  }

  // ---- legend ----
  const LABELS = { cargo: "Cargo traffic", tanker: "Tanker traffic", passenger: "Passenger traffic", other: "Other traffic" };

  // What the colours on the map mean, for the layers that are switched on and the tail colours in use.
  function showLegend() {
    const css = (name) => style.getPropertyValue(name).trim();
    const row = (shape, colour, text, glyph) => {
      const mark = el("i", glyph, shape);
      mark.style[shape === "ring" ? "borderColor" : shape === "plane" ? "color" : "background"] = colour;
      const key = el("span", undefined, "key");
      key.append(mark);
      const item = el("li");
      item.append(key, el("span", text));
      return item;
    };
    const rows = [];
    if (shown.ships) rows.push(row("dot", css("--blip"), "Ship"));
    if (shown.planes) rows.push(row("plane", css("--plane"), "Aircraft", "✈"));
    if (shown.ships || shown.planes) rows.push(row("ring", css("--odd"), "Odd blip: a rule matched"));
    if (shown.flow) {
      const kinds = group === "all" ? GROUPS : [group];
      if (tails.by_class) rows.push(...kinds.map((kind) => row("tail", tails[kind], `${LABELS[kind]} (mostly)`)));
      else rows.push(row("tail", INK, "Traffic, moving this way"));
    }
    if (shown.waiting) rows.push(row("dot", WAIT, "Where ships wait"));
    if (typeof Paddling !== "undefined") rows.push(...Paddling.legendRows().map((r) => row("square", r.colour, r.text)));
    document.getElementById("legend-list").replaceChildren(...rows);
  }

  // ---- tail settings ----
  const field = (name) => document.getElementById(`tail-${name}`);

  function showTails() {
    for (const [name, value] of Object.entries(tails)) {
      const input = field(name);
      if (input.type === "checkbox") input.checked = value; else input.value = String(value);
    }
    document.getElementById("tail-colours").hidden = !tails.by_class;
    showLegend();
  }

  function useTails(next, keep = true) {
    tails = { ...defaults, ...next };
    showTails();
    if (!keep) return;
    try {
      localStorage.setItem(STORE, JSON.stringify(tails));
    } catch (error) { /* private windows may refuse: the settings then last until the page closes */ }
    if (typeof Account !== "undefined") Account.saveTails(tails);
  }

  function bindTails() {
    for (const name of Object.keys(tails)) {
      field(name).addEventListener("input", (e) => {
        const input = e.target;
        const value = input.type === "checkbox" ? input.checked : input.type === "color" ? input.value : Number(input.value);
        useTails({ ...tails, [name]: value });
      });
    }
    document.getElementById("tail-reset").addEventListener("click", () => useTails(defaults));
    try {
      const kept = JSON.parse(localStorage.getItem(STORE) || "null");
      if (kept && typeof kept === "object") {
        const known = Object.fromEntries(Object.entries(kept).filter(([k, v]) => k in defaults && typeof v === typeof defaults[k]));
        useTails(known, false);
        return;
      }
    } catch (error) { /* unreadable: fall through to the defaults */ }
    showTails();
  }

  function start() {
    bindControls();
    bindTails();
    resize();
    load();
    setInterval(load, REFRESH_MS);
    if (!still) requestAnimationFrame(frame); // with reduced motion the lanes are shown without particles
  }

  // Settings from the signed-in person's account win over what this browser remembered.
  function setTails(saved, serverDefaults) {
    if (serverDefaults) defaults = { ...serverDefaults };
    if (saved) useTails(saved, false);
  }

  return { start, resize, drawStatic, shown, setTails, showLegend };
})();
