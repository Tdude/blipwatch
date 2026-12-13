"use strict";
// Encounters: pairs of blips that stay close at sea. Lists the ongoing and recent ones and links ongoing
// pairs on the map. Uses helpers from app.js (el, ago, view, toScreen, draw, select); started from there.

const Encounters = (() => {
  const REFRESH_MS = 15000;
  let ongoing = [];
  let recent = [];
  let signature = "";

  function line(e, now) {
    const item = el("li", undefined, e.likely ? "" : "unexplained");
    const button = el("button", `${e.a.name} + ${e.b.name}`, "linklike");
    button.type = "button";
    button.addEventListener("click", () => {
      view = { ...view, lon: e.lon, lat: e.lat, scale: Math.max(view.scale, 900) };
      select(e.a.id);
    });
    const when = now === null ? `${Math.round(e.minutes)} min so far` : `${Math.round(e.minutes)} min, ended ${ago(now - e.last)}`;
    const facts = el("span", `${when} · ${e.coast_km >= 15 ? "15+" : e.coast_km} km from the coast`, "muted");
    const reason = el("span", e.likely || "No dull explanation comes to mind", "reason");
    const reading = el("div", undefined, "reading");
    reading.hidden = true;
    const ask = Reader.button("What is this?", () => ({ a: e.a.id, b: e.b.id, started: e.started }), reading);
    item.append(button, facts, reason, ask, reading);
    return item;
  }

  function render(now) {
    const next = JSON.stringify([ongoing.map((e) => [e.a.id, e.b.id, Math.round(e.minutes)]), recent.map((e) => e.started)]);
    if (next === signature) return; // rebuilt only when something changed, so it stays clickable
    signature = next;
    document.getElementById("enc-empty").hidden = ongoing.length + recent.length > 0;
    document.getElementById("enc-ongoing").replaceChildren(...ongoing.map((e) => line(e, null)));
    document.getElementById("enc-recent-title").hidden = recent.length === 0;
    document.getElementById("enc-recent").replaceChildren(...recent.map((e) => line(e, now)));
  }

  async function load() {
    try {
      const response = await fetch("api/encounters");
      if (!response.ok) throw new Error(`server answered ${response.status}`);
      const data = await response.json();
      ongoing = data.ongoing;
      recent = data.recent;
      render(Date.now() / 1000);
      const near = data.nearest_helicopter;
      const heli = document.getElementById("enc-heli");
      heli.hidden = !near;
      if (near) {
        heli.textContent = `Helicopters in the air: ${near.helicopters}. Closest to a ship: ${near.helicopter.name}, ` +
          `${near.km} km from ${near.ship.name}.`;
      }
      draw();
    } catch (error) {
      document.getElementById("enc-empty").hidden = false;
      document.getElementById("enc-empty").textContent = `Encounters could not be loaded (${error.message}).`;
    }
  }

  // A dashed line between the two blips of every ongoing encounter.
  function drawLinks(ctx, color) {
    ctx.strokeStyle = color;
    ctx.lineWidth = 2;
    ctx.setLineDash([4, 3]);
    ctx.beginPath();
    for (const e of ongoing) {
      const a = blips.find((b) => b.id === e.a.id), b = blips.find((x) => x.id === e.b.id);
      if (!a || !b) continue;
      const [x1, y1] = toScreen(a.lon, a.lat), [x2, y2] = toScreen(b.lon, b.lat);
      ctx.moveTo(x1, y1);
      ctx.lineTo(x2, y2);
    }
    ctx.stroke();
    ctx.setLineDash([]);
  }

  function start() {
    load();
    setInterval(load, REFRESH_MS);
  }

  return { start, drawLinks };
})();
