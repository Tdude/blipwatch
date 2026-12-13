"use strict";
// Where ships say they are going: a count per country, and on request a flag and a short pointer on every
// ship bound for one country. These are intentions typed by crews, not observed tracks.
// Uses helpers from app.js (el, blips, toScreen, draw); started from there.

const Destinations = (() => {
  const REFRESH_MS = 30000;
  let data = { ships: 0, countries: [], working: 0, unclear: 0, none: 0 };
  let chosen = null; // country code whose lines are drawn
  let signature = "";
  const DASH = [5, 4];
  const TAIL_PX = 46; // length of the pointer drawn from a ship
  const GAP_PX = 9; // it starts a little away from the ship, so the ship stays readable
  const FRAME_MS = 80; // the whole map is redrawn for each step, so the march is kept slow
  const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  function render() {
    const next = JSON.stringify([data.countries.map((c) => [c.country, c.ships]), chosen]);
    if (next === signature) return;
    signature = next;
    const most = Math.max(1, ...data.countries.map((c) => c.ships));
    document.getElementById("dest-list").replaceChildren(...data.countries.map((c) => {
      const row = el("button", undefined, "dest-row" + (c.country === chosen ? " chosen" : ""));
      row.type = "button";
      row.setAttribute("aria-pressed", String(c.country === chosen));
      const bar = el("span", undefined, "dest-bar");
      bar.style.width = `${Math.max(2, Math.round((c.ships / most) * 100))}%`;
      row.append(el("span", `${flag(c.country)} ${c.name}`, "dest-name"), el("span", String(c.ships), "dest-count"), bar);
      row.addEventListener("click", () => {
        chosen = chosen === c.country ? null : c.country;
        render();
        draw();
      });
      return row;
    }));
    const read = data.countries.reduce((sum, c) => sum + c.ships, 0);
    document.getElementById("dest-note").textContent = data.ships === 0 ? "No ships yet."
      : `Read for ${read} of ${data.ships} ships. ${data.working} are working, not travelling; ` +
        `${data.unclear} typed something unreadable or local; ${data.none} typed nothing.`;
  }

  async function load() {
    try {
      const response = await fetch("api/destinations");
      if (!response.ok) throw new Error(`server answered ${response.status}`);
      data = await response.json();
      render();
    } catch (error) {
      document.getElementById("dest-note").textContent = `Destinations could not be loaded (${error.message}).`;
    }
  }

  // The flag of a two-letter country code, from the two "regional indicator" letters that make it up.
  function flag(code) {
    return String.fromCodePoint(...[...code].map((letter) => 0x1f1e6 + letter.charCodeAt(0) - 65));
  }

  // Each ship bound for the chosen country gets a short dashed line pointing that way, with the flag at its
  // end. The dashes march towards the flag unless the visitor has asked for less motion.
  function drawLines(ctx, color) {
    const target = data.countries.find((c) => c.country === chosen);
    if (!target) return;
    const [tx, ty] = toScreen(target.lon, target.lat);
    const emoji = flag(target.country);
    ctx.save();
    ctx.strokeStyle = color;
    ctx.lineWidth = 1.6;
    ctx.setLineDash(DASH);
    ctx.lineDashOffset = still ? 0 : -((performance.now() / 45) % (DASH[0] + DASH[1]));
    ctx.font = "15px system-ui, sans-serif";
    ctx.textAlign = "center";
    ctx.textBaseline = "middle";
    ctx.beginPath();
    const ends = [];
    for (const blip of blips) {
      if (blip.bound_for !== chosen) continue;
      const [x, y] = toScreen(blip.lon, blip.lat);
      const away = Math.hypot(tx - x, ty - y);
      if (away < 1) continue;
      const ux = (tx - x) / away, uy = (ty - y) / away;
      const reach = Math.min(TAIL_PX, away);
      ctx.moveTo(x + ux * GAP_PX, y + uy * GAP_PX);
      ctx.lineTo(x + ux * reach, y + uy * reach);
      ends.push([x + ux * (reach + 11), y + uy * (reach + 11)]);
    }
    ctx.stroke();
    ctx.setLineDash([]);
    for (const [x, y] of ends) ctx.fillText(emoji, x, y);
    ctx.restore();
  }

  function animate() {
    if (chosen && !still) draw();
    setTimeout(() => requestAnimationFrame(animate), FRAME_MS);
  }

  function start() {
    load();
    setInterval(load, REFRESH_MS);
    animate();
  }

  return { start, drawLines };
})();
