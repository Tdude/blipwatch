"use strict";
// The AI reader: asks the server to explain one blip or one encounter and shows the answer together with
// the facts the model was given. Everything is set with textContent: names and model output are outside text.

const Reader = (() => {
  const VERDICTS = { glitch: "Probably a data glitch", routine: "Looks routine", look: "Worth a second look",
                     unclear: "Too little to say" };

  // Fills `box` with the reading for `request` ({blip} or {a, b, started}).
  async function explain(request, box) {
    box.hidden = false;
    box.replaceChildren(el("p", "Reading…", "muted"));
    try {
      const response = await fetch("api/explain", { method: "POST", headers: { "Content-Type": "application/json" },
                                                     body: JSON.stringify(request) });
      const data = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(typeof data.detail === "string" ? data.detail : `server answered ${response.status}`);
      const facts = el("details", undefined, "facts-given");
      const list = el("ul");
      list.append(...data.facts.map((fact) => el("li", fact)));
      facts.append(el("summary", `Read by ${data.model} from these facts`), list);
      const tag = VERDICTS[data.verdict] ? [el("span", VERDICTS[data.verdict], `verdict verdict-${data.verdict}`)] : [];
      box.replaceChildren(...tag, el("p", data.text, "reading-text"), facts);
    } catch (error) {
      box.replaceChildren(el("p", error.message, "error"));
    }
  }

  function button(label, request, box) {
    const node = el("button", label, "ask");
    node.type = "button";
    node.addEventListener("click", () => explain(request(), box));
    return node;
  }

  return { explain, button };
})();
