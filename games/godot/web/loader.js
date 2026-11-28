// Starts the Godot engine inside the guest app's same-origin iframe (Play Game PRD section 5).
// No inline script (the page's CSP allows only same-origin scripts and WebAssembly compilation).
// Progress, failures and the start are reported to the guest app through window.cronphiGame,
// which Godot also reads (JavaScriptBridge) for the ticket.
(function () {
  "use strict";
  var host;
  try {
    host = window.parent !== window ? window.parent.cronphiGame : undefined;
  } catch (e) {
    host = undefined;
  }
  if (host) window.cronphiGame = host;

  function report(m) {
    try {
      if (host && typeof host.loader === "function") host.loader(m);
    } catch (e) {
      /* the guest app went away */
    }
  }

  fetch("config.json")
    .then(function (r) {
      if (!r.ok) throw new Error("The game files are incomplete");
      return r.json();
    })
    .then(function (config) {
      // Godot also asks for a secure context (HTTPS), but only threaded builds need one (for
      // SharedArrayBuffer). This build is single-threaded, so it runs over plain HTTP too, e.g.
      // the local demo on the Wi-Fi; production is HTTPS anyway.
      var missing = Engine.getMissingFeatures({ threads: false }).filter(function (m) {
        return m.indexOf("Secure Context") !== 0;
      });
      if (missing.length !== 0) {
        report({ type: "unsupported", missing: missing });
        return;
      }
      // Browsers only offer AudioWorklet in a secure context, and Godot's web audio needs it whatever
      // driver is picked (it always loads a position worklet). Without it (plain HTTP, e.g. the local
      // demo on the Wi-Fi) run silently rather than not at all; the game then hides its sound button.
      // (AudioWorkletNode can exist while context.audioWorklet doesn't, so test the latter.)
      var AC = window.BaseAudioContext || window.AudioContext || window.webkitAudioContext;
      window.cronphiNoAudio = !AC || !("audioWorklet" in AC.prototype);
      if (window.cronphiNoAudio) {
        config.args = (config.args || []).concat(["--audio-driver", "Dummy"]);
      }
      var engine = new Engine(config);
      return engine
        .startGame({
          onProgress: function (current, total) {
            report({ type: "progress", current: current, total: total });
          },
        })
        .then(function () {
          report({ type: "started" });
        });
    })
    .catch(function (err) {
      console.error("games: the engine did not start:", err);
      report({ type: "failed", message: String((err && err.message) || err) });
    });
})();
