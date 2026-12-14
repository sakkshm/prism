// One job, one page. Opened in a new tab from the console: shows the source
// resolution, every HLS rendition, the transcode latency and the images.
(function () {
  "use strict";

  var $ = function (id) { return document.getElementById(id); };
  var parts = location.pathname.split("/").filter(Boolean);
  var id = decodeURIComponent(parts[parts.length - 1] || "");
  var hls = null;
  var loaded = false;

  function api(path) {
    return fetch(path, { cache: "no-store" }).then(function (res) {
      if (!res.ok) {
        return res.json().catch(function () { return {}; }).then(function (body) {
          throw new Error(body.error || res.status + " " + res.statusText);
        });
      }
      return res.json();
    });
  }

  function text(tag, value, cls) {
    var el = document.createElement(tag);
    el.textContent = value;
    if (cls) el.className = cls;
    return el;
  }

  function fact(box, label, value) {
    var item = document.createElement("div");
    item.className = "fact";
    item.append(text("span", label, "k"), text("span", value, "v"));
    box.appendChild(item);
  }

  function ago(unix) {
    var s = Math.max(0, Math.floor(Date.now() / 1000 - unix));
    if (s < 60) return s + "s ago";
    if (s < 3600) return Math.floor(s / 60) + "m ago";
    if (s < 86400) return Math.floor(s / 3600) + "h ago";
    return Math.floor(s / 86400) + "d ago";
  }

  function bytes(n) {
    if (!n) return "-";
    if (n < 1048576) return (n / 1024).toFixed(1) + " KB";
    return (n / 1048576).toFixed(1) + " MB";
  }

  function renderInput(j) {
    var box = $("input-facts");
    box.replaceChildren();
    fact(box, "filename", j.filename || "-");
    fact(box, "source resolution", j.width && j.height ? j.width + " x " + j.height : "-");
    fact(box, "duration", j.duration_sec ? j.duration_sec.toFixed(1) + " s" : "-");
    fact(box, "upload size", bytes(j.size_bytes));
    fact(box, "transcode", j.transcode_ms ? (j.transcode_ms / 1000).toFixed(2) + " s" : "-");
    fact(box, "created", j.created_at ? ago(j.created_at) : "-");
  }

  function renderFiles(j) {
    var box = $("files");
    box.replaceChildren();
    if (!j.media) {
      box.appendChild(text("p", "outputs appear when the job completes", "hint"));
      return;
    }
    [
      ["master playlist", j.media.master],
      ["poster", j.media.poster],
      ["card thumbnail", j.media.small],
      ["storyboard", j.media.storyboard],
    ].forEach(function (pair) {
      fact(box, pair[0], pair[1]);
    });
  }

  function renderImages(j) {
    var box = $("thumbs");
    box.replaceChildren();
    if (!j.media) return;
    [
      ["poster 1280x720", j.media.poster],
      ["card 320x180", j.media.small],
      ["storyboard 3x3", j.media.storyboard],
    ].forEach(function (pair) {
      var fig = document.createElement("figure");
      var a = document.createElement("a");
      a.href = pair[1];
      a.target = "_blank";
      a.rel = "noopener";
      var img = document.createElement("img");
      img.src = pair[1];
      img.alt = pair[0];
      a.appendChild(img);
      fig.append(a, text("figcaption", pair[0]));
      box.appendChild(fig);
    });
  }

  function renderRenditions(j) {
    var body = $("renditions");
    body.replaceChildren();
    if (!j.media) {
      body.appendChild(text("tr", "not rendered yet", "hint"));
      return;
    }

    fetch(j.media.master, { cache: "no-store" }).then(function (res) { return res.text(); }).then(function (master) {
      var rows = parseMaster(master);
      if (!rows.length) {
        body.appendChild(text("tr", "no renditions in master.m3u8", "hint"));
        return;
      }
      var inputHeight = j.height || 0;
      body.replaceChildren();
      rows.forEach(function (r) {
        var tr = document.createElement("tr");
        tr.appendChild(text("td", r.height + "p"));
        tr.appendChild(text("td", r.width + " x " + r.height));
        tr.appendChild(text("td", (r.bandwidth / 1e6).toFixed(1) + " Mbps"));
        var scale = inputHeight ? (r.height / inputHeight).toFixed(2) + "x" : "-";
        tr.appendChild(text("td", scale));
        var link = document.createElement("a");
        link.href = j.media.master.replace(/[^/]+$/, "") + r.uri;
        link.target = "_blank";
        link.rel = "noopener";
        link.textContent = r.uri;
        var td = document.createElement("td");
        td.appendChild(link);
        tr.appendChild(td);

        // Download this rendition as one file: fetch its variant playlist,
        // pull every segment and save the concatenation (a valid MPEG-TS
        // stream). Sizes differ per rendition because bitrates do.
        var dlTd = document.createElement("td");
        var dl = document.createElement("button");
        dl.className = "btn ghost small";
        var approx = j.duration_sec && r.bandwidth ? " (~" + bytes(r.bandwidth * j.duration_sec / 8) + ")" : "";
        dl.textContent = "download " + r.height + "p" + approx;
        dl.addEventListener("click", function () { downloadRendition(j, r, dl); });
        dlTd.appendChild(dl);
        tr.appendChild(dlTd);
        body.appendChild(tr);
      });
    }).catch(function (err) {
      body.replaceChildren(text("tr", err.message, "hint"));
    });
  }

  function downloadRendition(j, r, btn) {
    btn.disabled = true;
    btn.textContent = "preparing...";
    var variantUrl = j.media.master.replace(/[^/]+$/, "") + r.uri;
    var base = variantUrl.replace(/[^/]+$/, "");
    fetch(variantUrl, { cache: "no-store" })
      .then(function (res) { if (!res.ok) throw new Error("playlist " + res.status); return res.text(); })
      .then(function (pl) {
        var segs = pl.split(/\r?\n/).map(function (l) { return l.trim(); })
          .filter(function (l) { return l && l[0] !== "#"; });
        if (!segs.length) throw new Error("no segments in " + r.uri);
        btn.textContent = "fetching 0/" + segs.length;
        var chain = Promise.resolve([]);
        segs.forEach(function (seg, i) {
          chain = chain.then(function (bufs) {
            return fetch(base + seg, { cache: "no-store" }).then(function (res) {
              if (!res.ok) throw new Error("segment " + res.status);
              return res.arrayBuffer();
            }).then(function (buf) {
              btn.textContent = "fetching " + (i + 1) + "/" + segs.length;
              bufs.push(buf);
              return bufs;
            });
          });
        });
        return chain;
      })
      .then(function (bufs) {
        var blob = new Blob(bufs, { type: "video/mp2t" });
        var a = document.createElement("a");
        a.href = URL.createObjectURL(blob);
        var stem = (j.filename || "job").replace(/\.[^.]+$/, "");
        a.download = stem + "-" + r.height + "p.ts";
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(function () { URL.revokeObjectURL(a.href); }, 5000);
        btn.textContent = "saved " + bytes(blob.size);
      })
      .catch(function (err) {
        btn.textContent = "failed: " + err.message;
      })
      .then(function () { btn.disabled = false; });
  }

  function parseMaster(text) {
    var lines = text.split(/\r?\n/);
    var out = [];
    for (var i = 0; i < lines.length; i++) {
      var line = lines[i].trim();
      if (line.indexOf("#EXT-X-STREAM-INF:") !== 0) continue;
      var res = /RESOLUTION=(\d+)x(\d+)/.exec(line);
      var bw = /BANDWIDTH=(\d+)/.exec(line);
      var uri = (lines[i + 1] || "").trim();
      if (!res || !uri) continue;
      out.push({
        width: parseInt(res[1], 10),
        height: parseInt(res[2], 10),
        bandwidth: bw ? parseInt(bw[1], 10) : 0,
        uri: uri,
      });
    }
    return out;
  }

  function renderLevels(j) {
    var box = $("levels");
    box.replaceChildren();

    if (!j.media) {
      box.appendChild(text("span", "-", "hint"));
      return;
    }

    var auto = document.createElement("button");
    auto.className = "btn ghost small";
    auto.textContent = "auto";
    auto.addEventListener("click", function () { if (hls) hls.currentLevel = -1; });
    box.appendChild(auto);

    if (!hls) {
      box.appendChild(text("span", "native player", "hint"));
      return;
    }

    hls.levels.forEach(function (level, i) {
      var b = document.createElement("button");
      b.className = "btn ghost small";
      b.textContent = (level.height || "?") + "p";
      b.title = Math.round((level.bitrate || 0) / 1000) + " kbps";
      b.addEventListener("click", function () { hls.currentLevel = i; });
      box.appendChild(b);
    });
  }

  function renderActive(data) {
    var level = data.level;
    $("active-level").textContent = level >= 0
      ? "playing " + (level.height || "?") + "p at " + Math.round((level.bitrate || 0) / 1000) + " kbps"
      : "auto quality";
  }

  function startPlayer(j) {
    if (!j.media) return;
    var video = $("video");

    if (window.Hls && window.Hls.isSupported()) {
      hls = new window.Hls({ enableWorker: false });
      hls.loadSource(j.media.master);
      hls.attachMedia(video);
      hls.on(window.Hls.Events.MANIFEST_PARSED, function () {
        renderLevels(j);
      });
      hls.on(window.Hls.Events.LEVEL_SWITCHED, function (_evt, data) {
        renderActive(data);
      });
    } else if (video.canPlayType("application/vnd.apple.mpegurl")) {
      video.src = j.media.master;
      $("active-level").textContent = "native HLS";
    } else {
      $("state-note").textContent = "this browser cannot play HLS";
    }
  }

  function render(j) {
    var status = String(j.status || "").toLowerCase();
    $("title").textContent = j.filename || "job";
    $("job-id").textContent = j.id || id;
    var badge = $("badge");
    badge.className = "badge " + status;
    badge.textContent = status || "unknown";

    renderInput(j);
    renderFiles(j);

    if (status === "completed") {
      $("state-note").textContent = "";
      renderRenditions(j);
      renderImages(j);
      if (!loaded) {
        loaded = true;
        startPlayer(j);
        renderLevels(j);
      }
    } else if (status === "failed") {
      $("state-note").textContent = j.error || "transcode failed";
      $("video").hidden = true;
    } else {
      $("state-note").textContent = "waiting for the worker, this page refreshes itself";
      $("video").hidden = true;
      setTimeout(load, 3000);
    }
  }

  function load() {
    if (!id) {
      $("state-note").textContent = "missing job id";
      return;
    }
    api("/v1/jobs/" + encodeURIComponent(id)).then(render).catch(function (err) {
      $("state-note").textContent = err.message;
    });
  }

  load();
})();
