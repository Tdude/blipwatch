"use strict";
// Paddling: wind, waves, water temperature and sea level at preset spots and at any place picked on the
// map, judged by the server against the limits set here (api/paddling). Limits are kept in this browser.
// Uses helpers from app.js (el, toScreen, toWorld, draw, size) and Flow.showLegend; started from app.js.

const Paddling = (() => {
  const STORE = "blipwatch-paddling";
  const REFRESH_MS = 10 * 60 * 1000;
  const MARK = 13; // side of a spot's square, in pixels
  const LEVELS = {
    go: { colour: "#2e9e5b", glyph: "✓", label: "Within your limits" },
    careful: { colour: "#e8b62c", glyph: "!", label: "Close to a limit" },
    no: { colour: "#ee2a7b", glyph: "✕", label: "Over a limit" },
    unknown: { colour: "#9a948a", glyph: "?", label: "No forecast" },
  };
  const LIMIT_FIELDS = ["wind", "gust", "wave", "water"];
  const POINTS = ["N", "NE", "E", "SE", "S", "SW", "W", "NW"];
  const $id = (id) => document.getElementById(id);

  let on = false;
  let limits = { wind: 8, gust: 12, wave: 1, water: 3 };
  let spots = [];
  let chosen = null; // the spot or picked place shown in the card
  let picking = false;
  let timer = null;

  const query = () => LIMIT_FIELDS.map((name) => `${name}=${encodeURIComponent(limits[name])}`).join("&");
  const from = (degrees) => (degrees === null ? "" : ` from ${POINTS[Math.round(degrees / 45) % 8]}`);
  const value = (number, unit, digits = 1) => (number === null ? "no data" : `${number.toFixed(digits)} ${unit}`);
  const clock = (seconds) => new Date(seconds * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });

  function remember() {
    try {
      localStorage.setItem(STORE, JSON.stringify({ on, limits }));
    } catch (error) { /* private windows may refuse: the settings then last until the page closes */ }
  }

  function note(text) {
    $id("pad-note").textContent = text;
  }

  async function ask(url) {
    const response = await fetch(url);
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(typeof data.detail === "string" ? data.detail : `server answered ${response.status}`);
    return data;
  }

  async function load() {
    if (!on) return;
    try {
      const data = await ask(`api/paddling?${query()}`);
      spots = data.spots;
      const counts = spots.reduce((sum, s) => ({ ...sum, [s.level]: (sum[s.level] || 0) + 1 }), {});
      note(`${counts.go || 0} spots within your limits, ${counts.careful || 0} close, ${counts.no || 0} over. ` +
           `Forecast fetched ${clock(data.fetched)}. A model's guess, coarse near the coast: not for navigation.`);
      if (chosen && chosen.name) chosen = spots.find((s) => s.name === chosen.name) || chosen;
      showChosen();
      draw();
    } catch (error) {
      note(`Paddling weather could not be loaded: ${error.message}`);
    }
  }

  async function lookUp(lon, lat) {
    note("Looking up that place…");
    try {
      chosen = await ask(`api/paddling/point?lat=${lat.toFixed(3)}&lon=${lon.toFixed(3)}&${query()}`);
      note("");
      showChosen();
      draw();
    } catch (error) {
      note(error.message);
    }
  }

  function showChosen() {
    const box = $id("pad-detail");
    if (!chosen || !chosen.now) {
      box.replaceChildren();
      return;
    }
    const now = chosen.now, level = LEVELS[chosen.level];
    const title = el("h3", chosen.name || `${chosen.lat.toFixed(2)}° N, ${chosen.lon.toFixed(2)}° E`);
    const tag = el("p", `${level.glyph} ${level.label}`, "pad-tag");
    tag.style.background = level.colour;
    const reasons = el("ul", undefined, "pad-reasons");
    reasons.append(...chosen.reasons.map((text) => el("li", text)));
    const facts = el("dl", undefined, "facts");
    const rows = [
      ["Wind", `${value(now.wind, "m/s")}${from(now.wind_from)}, gusts ${value(now.gust, "m/s")}`],
      ["Waves", now.wave === null ? "no data" : `${now.wave.toFixed(1)} m${from(now.wave_from)}, every ${value(now.wave_period, "s", 0)}`],
      ["Water", value(now.water, "°C")],
      ["Air", value(now.air, "°C")],
      ["Sea level", now.sea_level === null ? "no data" : `${now.sea_level >= 0 ? "+" : "−"}${Math.abs(now.sea_level * 100).toFixed(0)} cm (tide included)`],
    ];
    for (const [name, text] of rows) facts.append(el("dt", name), el("dd", text));
    const parts = [title, tag, reasons, facts];
    if (chosen.later) {
      const later = LEVELS[chosen.later.level];
      const why = chosen.later.reasons.length ? `: ${chosen.later.reasons.join("; ")}` : "";
      parts.push(el("p", `Worst of the next 6 hours, at ${clock(chosen.later.time)}: ${later.label.toLowerCase()}${why}.`, "muted"));
    }
    box.replaceChildren(...parts);
  }

  // Squares, not dots: a spot is a place, not a vessel. The glyph repeats what the colour says.
  function drawSpots(ctx) {
    if (!on) return;
    const { w, h } = size();
    ctx.save();
    ctx.font = "700 10px system-ui, sans-serif";
    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    const all = chosen && !chosen.name ? [...spots, chosen] : spots;
    for (const spot of all) {
      const [x, y] = toScreen(spot.lon, spot.lat);
      if (x < -MARK || y < -MARK || x > w + MARK || y > h + MARK) continue;
      const level = LEVELS[spot.level];
      const picked = chosen && chosen.lat === spot.lat && chosen.lon === spot.lon;
      const side = picked ? MARK + 6 : MARK;
      ctx.fillStyle = level.colour;
      ctx.strokeStyle = "#141216";
      ctx.lineWidth = picked ? 3 : 1.5;
      ctx.fillRect(x - side / 2, y - side / 2, side, side);
      ctx.strokeRect(x - side / 2, y - side / 2, side, side);
      ctx.fillStyle = "#141216";
      ctx.fillText(level.glyph, x, y + 0.5);
    }
    ctx.restore();
  }

  // A click on the map: true when it was ours (a spot, or a place being picked).
  function click(x, y) {
    if (!on) return false;
    if (picking) {
      setPicking(false);
      const [lon, lat] = toWorld(x, y);
      lookUp(lon, lat);
      return true;
    }
    const hit = spots.find((spot) => {
      const [sx, sy] = toScreen(spot.lon, spot.lat);
      return Math.abs(sx - x) <= MARK && Math.abs(sy - y) <= MARK;
    });
    if (!hit) return false;
    chosen = hit;
    showChosen();
    draw();
    return true;
  }

  function setPicking(value) {
    picking = value;
    $id("pad-pick").setAttribute("aria-pressed", String(value));
    $id("pad-pick").textContent = value ? "Now click the water…" : "Pick a place on the map";
    document.getElementById("map").classList.toggle("picking", value);
  }

  function setOn(value) {
    on = value;
    $id("pad-on").checked = value;
    $id("pad-body").hidden = !value;
    if (!value) setPicking(false);
    clearInterval(timer);
    if (value) {
      load();
      timer = setInterval(load, REFRESH_MS);
    }
    Flow.showLegend();
    draw();
  }

  function legendRows() {
    return on ? Object.values(LEVELS).slice(0, 3).map((level) => ({ colour: level.colour, text: `Paddling: ${level.label.toLowerCase()}` })) : [];
  }

  function start(available) {
    if (!available) {
      $id("paddling").hidden = true;
      return;
    }
    try {
      const kept = JSON.parse(localStorage.getItem(STORE) || "null");
      if (kept && typeof kept === "object") {
        for (const name of LIMIT_FIELDS) if (typeof kept.limits?.[name] === "number") limits = { ...limits, [name]: kept.limits[name] };
        on = kept.on === true;
      }
    } catch (error) { /* unreadable: the defaults stand */ }
    for (const name of LIMIT_FIELDS) {
      const input = $id(`pad-${name}`);
      input.value = String(limits[name]);
      input.addEventListener("change", () => {
        const number = Number(input.value);
        if (input.value === "" || !Number.isFinite(number) || number < Number(input.min) || number > Number(input.max)) {
          input.value = String(limits[name]); // out of range: keep the last good value
          return;
        }
        limits = { ...limits, [name]: number };
        remember();
        load();
        if (chosen && !chosen.name) lookUp(chosen.lon, chosen.lat);
      });
    }
    $id("pad-on").addEventListener("change", (e) => {
      setOn(e.target.checked);
      remember();
    });
    $id("pad-pick").addEventListener("click", () => setPicking(!picking));
    setOn(on);
  }

  return { start, drawSpots, click, legendRows };
})();
