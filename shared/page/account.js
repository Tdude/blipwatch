"use strict";
// Who is looking: sign-in, sign-out, and saving this person's layers. Rules are saved by app.js through
// the same account on the server. Uses el() from app.js; started from there.

const Account = (() => {
  let me = { user: null, login_required: false, can_edit: true, layers: null, show_military: null };
  const $id = (id) => document.getElementById(id);
  const LAYERS = ["ships", "planes", "flow", "waiting"];

  async function send(url, method, body) {
    const response = await fetch(url, { method, headers: { "Content-Type": "application/json" },
                                        body: body === undefined ? undefined : JSON.stringify(body) });
    const data = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(typeof data.detail === "string" ? data.detail : `server answered ${response.status}`);
    return data;
  }

  function currentLayers() {
    const layers = { flow_group: $id("flow-group").value };
    for (const name of LAYERS) layers[name] = $id(`layer-${name}`).checked;
    return layers;
  }

  // Sets the controls and tells flow.js through the same events a click would send.
  function applyLayers(layers) {
    for (const name of LAYERS) {
      const box = $id(`layer-${name}`);
      if (box.checked !== layers[name]) {
        box.checked = layers[name];
        box.dispatchEvent(new Event("change"));
      }
    }
    const group = $id("flow-group");
    if (group.value !== layers.flow_group) {
      group.value = layers.flow_group;
      group.dispatchEvent(new Event("change"));
    }
  }

  // An invite arrives after the "#", which browsers do not send to servers or pass on to other sites.
  // It is read once and taken out of the address at once, so it does not stay in the browser's history.
  const invite = (() => {
    const found = /^#invite=([A-Za-z0-9_-]{20,100})$/.exec(location.hash);
    if (!found) return null;
    history.replaceState(null, "", location.pathname + location.search);
    return found[1];
  })();

  function render() {
    const signedIn = me.user !== null;
    const joining = !signedIn && invite !== null;
    $id("account").hidden = !me.login_required && !joining;
    $id("login-form").hidden = signedIn || joining;
    $id("join-form").hidden = !joining;
    $id("invite-row").hidden = !(signedIn && me.user.admin);
    $id("signed-in").hidden = !signedIn;
    if (signedIn) $id("who").textContent = me.user.name + (me.user.admin ? " (admin)" : "");
    $id("admin-row").hidden = !(signedIn && me.user.admin);
    $id("admin-military").checked = me.show_military === true;
    $id("rule-form").hidden = !me.can_edit;
    $id("rule-list").classList.toggle("readonly", !me.can_edit);
    $id("rules-note").textContent = me.can_edit
      ? (signedIn ? "These are your own rules, saved to your account." : "A rule says what counts as odd, and what it probably means.")
      : "A rule says what counts as odd. Sign in to change them.";
  }

  function bind() {
    // An invite link pasted into a tab that already shows the page changes only the "#": load it properly.
    window.addEventListener("hashchange", () => { if (location.hash.startsWith("#invite=")) location.reload(); });
    $id("login-form").addEventListener("submit", async (event) => {
      event.preventDefault();
      $id("login-error").textContent = "";
      try {
        await send("api/login", "POST", { name: $id("login-name").value, password: $id("login-password").value });
        location.reload(); // simplest way to load this person's rules, layers and picture
      } catch (error) {
        $id("login-password").value = "";
        $id("login-error").textContent = error.message;
      }
    });
    $id("join-form").addEventListener("submit", async (event) => {
      event.preventDefault();
      $id("join-error").textContent = "";
      if ($id("join-password").value !== $id("join-again").value) {
        $id("join-error").textContent = "The two passwords differ.";
        return;
      }
      try {
        await send("api/join", "POST", { invite: invite || "", name: $id("join-name").value,
                                         password: $id("join-password").value });
        location.reload();
      } catch (error) {
        $id("join-error").textContent = error.message;
      }
    });
    $id("invite-make").addEventListener("click", async () => {
      try {
        const made = await send("api/admin/invites", "POST", {});
        $id("invite-link").value = `${location.origin}${location.pathname}#invite=${made.invite}`;
        $id("invite-made").hidden = false;
        $id("invite-note").textContent = `Works once, for ${made.days} days. It is shown only now.`;
        $id("invite-link").select();
      } catch (error) {
        $id("account-error").textContent = error.message;
      }
    });
    $id("invite-copy").addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText($id("invite-link").value);
        $id("invite-note").textContent = "Copied. Works once, for a week.";
      } catch (error) {
        $id("invite-link").select();
        $id("invite-note").textContent = "Could not copy by itself: the link is selected, copy it by hand.";
      }
    });
    $id("logout").addEventListener("click", async () => {
      await send("api/logout", "POST").catch(() => {});
      location.reload();
    });
    $id("admin-military").addEventListener("change", async (event) => {
      try {
        await send("api/admin/military", "PUT", { on: event.target.checked });
        location.reload();
      } catch (error) {
        event.target.checked = !event.target.checked;
        $id("account-error").textContent = error.message;
      }
    });
    for (const id of [...LAYERS.map((name) => `layer-${name}`), "flow-group"]) {
      $id(id).addEventListener("change", () => {
        if (me.user) send("api/layers", "PUT", currentLayers()).catch((error) => { $id("account-error").textContent = error.message; });
      });
    }
  }

  async function start() {
    bind();
    try {
      me = await send("api/me", "GET");
    } catch (error) {
      $id("account-error").textContent = `Could not check who is signed in (${error.message}).`;
    }
    render();
    if (me.layers) applyLayers(me.layers);
    Flow.setTails(me.tails, me.tail_defaults);
  }

  let tailTimer = null;
  // Sliders fire many times a second: wait until they rest before writing to the account.
  function saveTails(tails) {
    if (!me.user) return;
    clearTimeout(tailTimer);
    tailTimer = setTimeout(() => {
      send("api/tails", "PUT", tails).catch((error) => { $id("account-error").textContent = error.message; });
    }, 600);
  }

  return { start, saveTails, canEdit: () => me.can_edit };
})();
