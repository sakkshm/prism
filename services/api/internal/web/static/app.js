// Console for the prism pipeline. No framework, no build step: one file that
// polls the API, uploads straight to S3 and plays the HLS output.
(function () {
  "use strict";

  var $ = function (id) { return document.getElementById(id); };

  var BURST_TOTAL = 15;
  var BURST_WIDTH = 3;

  var state = { file: null, busy: false, hls: null, jobs: [] };

  // --- api ----------------------------------------------------------------

  function api(path, opts) {
    return fetch(path, opts).then(function (res) {
      if (!res.ok) {
        return res.json().catch(function () { return {}; }).then(function (body) {
          throw new Error(body.error || res.status + " " + res.statusText);
        });
      }
      return res.json();
    });
  }

  function setStatus(text) { $("upload-status").textContent = text; }
  function setProgress(ratio) { $("bar").style.width = Math.round(ratio * 100) + "%"; }
  function setBusy(busy) {
    state.busy = busy;
    $("pick").disabled = busy;
    $("burst").disabled = busy || !state.file;
    $("poison").disabled = busy;
  }

  // --- telemetry ----------------------------------------------------------

  function pollHealth() {
    return fetch("/healthz", { cache: "no-store" }).then(function (res) {
      markHealth(res.ok);
    }).catch(function () { markHealth(false); });
  }

  function markHealth(ok) {
    var el = $("health");
    el.className = "health " + (ok ? "up" : "down");
    el.textContent = ok ? "healthy" : "unhealthy";
  }

  function pollMetrics() {
    return api("/v1/metrics").then(function (m) {
      // queued/processing come from the job list instead: SQS only refreshes
      // its approximate counts about once a minute, which looks frozen in a
      // short demo. The other two are real-time enough.
      $("m-dlq").textContent = m.dlq_visible;
      $("m-workers").textContent = m.workers_running;
      $("revision").textContent = m.revision ? "rev " + m.revision.slice(0, 7) : "rev -";
      renderCells(m.workers_running);
    }).catch(function () {
      ["m-dlq", "m-workers"].forEach(function (id) {
        $(id).textContent = "-";
      });
    });
  }

  function renderCells(running) {
    var box = $("m-cells");
    var wanted = Math.max(0, Math.min(8, running));
    while (box.children.length < 8) box.appendChild(document.createElement("i"));
    for (var i = 0; i < box.children.length; i++) {
      box.children[i].className = i < wanted ? "on" : "";
    }
  }

  // --- job list -----------------------------------------------------------

  function pollJobs() {
    return api("/v1/jobs").then(function (body) {
      renderJobs(body.jobs || []);
    }).catch(function () {
      // Keep the last good list on screen; the health dot already shows the API
      // is unreachable.
    });
  }

  function ago(unix) {
    var s = Math.max(0, Math.floor(Date.now() / 1000 - unix));
    if (s < 60) return s + "s ago";
    if (s < 3600) return Math.floor(s / 60) + "m ago";
    if (s < 86400) return Math.floor(s / 3600) + "h ago";
    return Math.floor(s / 86400) + "d ago";
  }

  function metaOf(j) {
    var status = String(j.status).toLowerCase();
    if (status === "completed") {
      var parts = [];
      if (j.width && j.height) parts.push(j.width + "x" + j.height);
      if (j.duration_sec) parts.push(j.duration_sec.toFixed(1) + "s");
      if (j.renditions && j.renditions.length) parts.push(j.renditions.join(" "));
      if (j.transcode_ms) parts.push((j.transcode_ms / 1000).toFixed(1) + "s transcode");
      return parts.join(" / ");
    }
    if (status === "failed") return "failed " + ago(j.created_at);
    if (status === "processing") return "transcoding, claimed " + ago(j.created_at);
    return "queued " + ago(j.created_at);
  }

  function renderJobs(jobs) {
    state.jobs = jobs;
    var list = $("list");
    list.replaceChildren();
    $("empty").hidden = jobs.length > 0;
    jobs.forEach(function (j) { list.appendChild(jobRow(j)); });

    // shortcut: counts cover the latest 50 jobs the list returns; fine for a
    // demo, replace with a DynamoDB status count if the table grows.
    var pending = 0, processing = 0;
    jobs.forEach(function (j) {
      var s = String(j.status).toLowerCase();
      if (s === "pending") pending++;
      else if (s === "processing") processing++;
    });
    $("m-visible").textContent = pending;
    $("m-inflight").textContent = processing;
  }

  function jobRow(j) {
    var status = String(j.status).toLowerCase();
    var li = document.createElement("li");
    li.className = "job";

    var badge = document.createElement("span");
    badge.className = "badge " + status;
    badge.textContent = status;

    var name = document.createElement("a");
    name.className = "jname";
    name.href = "/jobs/" + encodeURIComponent(j.id);
    name.target = "_blank";
    name.rel = "noopener";
    name.textContent = j.filename;
    name.title = "open input, renditions and latency in a new tab";

    var meta = document.createElement("span");
    meta.className = "jmeta";
    meta.textContent = metaOf(j);
    meta.title = meta.textContent;

    var action = document.createElement("button");
    action.className = "btn ghost small";
    if (status === "completed" && j.media) {
      action.textContent = "play";
      action.addEventListener("click", function () { play(j); });
    } else {
      action.textContent = "\u00d7";
      action.disabled = true;
      action.style.visibility = "hidden";
    }

    li.append(badge, name, meta, action);
    if (j.error) {
      var err = document.createElement("span");
      err.className = "jerr";
      err.textContent = j.error;
      li.appendChild(err);
    }
    return li;
  }

  // --- player -------------------------------------------------------------

  function play(j) {
    $("player").hidden = false;
    $("player-title").textContent = j.filename;
    $("img-poster").src = j.media.poster;
    $("img-storyboard").src = j.media.storyboard;

    var video = $("video");
    if (state.hls) { state.hls.destroy(); state.hls = null; }
    video.removeAttribute("src");
    video.load();

    if (window.Hls && window.Hls.isSupported()) {
      var hls = new window.Hls({ enableWorker: false });
      hls.loadSource(j.media.master);
      hls.attachMedia(video);
      state.hls = hls;
    } else if (video.canPlayType("application/vnd.apple.mpegurl")) {
      video.src = j.media.master;
    } else {
      setStatus("this browser cannot play HLS");
      return;
    }
    video.play().catch(function () { /* autoplay blocked; the user can press play */ });
    $("player").scrollIntoView({ behavior: "smooth", block: "nearest" });
  }

  function closePlayer() {
    $("player").hidden = true;
    if (state.hls) { state.hls.destroy(); state.hls = null; }
    $("video").pause();
    $("video").removeAttribute("src");
    $("video").load();
  }

  // --- upload -------------------------------------------------------------

  function createJob(blob) {
    return api("/v1/jobs", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ filename: blob.name, size_bytes: blob.size }),
    });
  }

  // XHR rather than fetch: upload progress events are what the bar needs.
  function putObject(job, blob, onProgress) {
    return new Promise(function (resolve, reject) {
      var xhr = new XMLHttpRequest();
      xhr.open("PUT", job.upload_url);
      xhr.setRequestHeader("Content-Type", job.content_type);
      xhr.upload.addEventListener("progress", function (e) {
        if (onProgress && e.lengthComputable) onProgress(e.loaded / e.total);
      });
      xhr.addEventListener("load", function () {
        if (xhr.status >= 200 && xhr.status < 300) resolve(job);
        else reject(new Error("upload failed: S3 answered " + xhr.status));
      });
      xhr.addEventListener("error", function () { reject(new Error("upload failed: network error")); });
      xhr.addEventListener("abort", function () { reject(new Error("upload aborted")); });
      xhr.send(blob);
    });
  }

  function upload(file, onProgress) {
    return createJob(file).then(function (job) { return putObject(job, file, onProgress); });
  }

  function uploadSingle() {
    if (!state.file || state.busy) return;
    setBusy(true);
    setProgress(0);
    setStatus("requesting upload url");
    upload(state.file, function (ratio) {
      setProgress(ratio);
      setStatus("uploading " + Math.round(ratio * 100) + "%");
    }).then(function (job) {
      setProgress(1);
      setStatus("queued " + job.job_id);
      return pollJobs();
    }).catch(function (err) {
      setStatus(err.message);
      setProgress(0);
    }).then(function () { setBusy(false); });
  }

  // 15 jobs queued, at most 3 uploads in flight. The queue-depth metric and the
  // autoscaler are what this is for.
  function runBurst() {
    if (!state.file || state.busy) return;
    var file = state.file;
    var pending = [];
    for (var i = 0; i < BURST_TOTAL; i++) pending.push(i);

    var done = 0;
    var failed = 0;
    setBusy(true);
    setProgress(0);
    setStatus("burst: 0/" + BURST_TOTAL);

    function lane() {
      if (!pending.length) return Promise.resolve();
      pending.pop();
      return upload(file).then(function () {
        done++;
      }).catch(function (err) {
        done++;
        failed++;
        console.warn("burst upload failed:", err.message);
      }).then(function () {
        setProgress(done / BURST_TOTAL);
        setStatus("burst: " + done + "/" + BURST_TOTAL + (failed ? " (" + failed + " failed)" : ""));
        return lane();
      });
    }

    var lanes = [];
    for (var n = 0; n < BURST_WIDTH; n++) lanes.push(lane());

    Promise.all(lanes).then(function () {
      setStatus("burst queued: " + (BURST_TOTAL - failed) + "/" + BURST_TOTAL);
      return pollJobs();
    }).then(function () { setBusy(false); });
  }

  // A broken mp4: ffprobe fails, the worker retries three deliveries, the
  // message lands in the DLQ and the alarm fires.
  function poisonPill() {
    if (state.busy) return;
    var bytes = new Uint8Array(8192);
    crypto.getRandomValues(bytes);
    var name = "poison-" + Date.now() + ".mp4";
    var blob = new File([bytes], name, { type: "video/mp4" });

    setBusy(true);
    setProgress(0);
    setStatus("uploading poison pill");
    upload(blob).then(function (job) {
      setProgress(1);
      setStatus("poison pill queued " + job.job_id + ": watch the DLQ count");
      return pollJobs();
    }).catch(function (err) {
      setStatus(err.message);
    }).then(function () { setBusy(false); });
  }

  // --- file picking -------------------------------------------------------

  function acceptFile(file) {
    if (!file) return;
    state.file = file;
    $("filename").textContent = file.name + " / " + (file.size / 1048576).toFixed(1) + " MB";
    $("burst").disabled = state.busy;
    setStatus("");
    setProgress(0);
  }

  function wireEvents() {
    $("pick").addEventListener("click", function () { $("file").click(); });
    $("file").addEventListener("change", function () {
      acceptFile($("file").files[0]);
      uploadSingle();
    });

    var drop = $("drop");
    ["dragenter", "dragover"].forEach(function (ev) {
      drop.addEventListener(ev, function (e) { e.preventDefault(); drop.classList.add("over"); });
    });
    ["dragleave", "drop"].forEach(function (ev) {
      drop.addEventListener(ev, function (e) { e.preventDefault(); drop.classList.remove("over"); });
    });
    drop.addEventListener("drop", function (e) {
      if (e.dataTransfer.files.length) {
        acceptFile(e.dataTransfer.files[0]);
        uploadSingle();
      }
    });

    $("burst").addEventListener("click", runBurst);
    $("poison").addEventListener("click", poisonPill);
    $("refresh").addEventListener("click", pollJobs);
    $("close-player").addEventListener("click", closePlayer);
  }

  // --- start --------------------------------------------------------------

  wireEvents();
  renderCells(0);
  pollHealth();
  pollMetrics();
  pollJobs();

  setInterval(pollHealth, 3000);
  setInterval(pollMetrics, 3000);
  setInterval(pollJobs, 4000);
})();
