(function () {
  "use strict";

  function $(id) { return document.getElementById(id); }

  var metaVersionEl = $("metaVersion");
  var protocolVersionEl = $("protocolVersion");
  var dirFormEl = $("dirForm");
  var dirInputEl = $("dirInput");
  var reloadConfigEl = $("reloadConfig");
  var configInfoEl = $("configInfo");
  var configWarningsEl = $("configWarnings");
  var errorBannerEl = $("errorBanner");
  var errorTextEl = $("errorText");
  var errorDismissEl = $("errorDismiss");

  var suggestOnEl = $("suggestOn");
  var suggestAgentEl = $("suggestAgent");
  var suggestTimeoutEl = $("suggestTimeout");
  var suggestPreviewBtnEl = $("suggestPreviewBtn");
  var suggestNoteEl = $("suggestNote");
  var suggestResultsEl = $("suggestResults");
  var suggestListEl = $("suggestList");
  var suggestApplyBtnEl = $("suggestApplyBtn");
  var suggestStatusEl = $("suggestStatus");

  var reviewFilterEl = $("reviewFilter");
  var reviewGroupsEl = $("reviewGroups");
  var reviewsLoadingEl = $("reviewsLoading");
  var reviewsAllOnEl = $("reviewsAllOn");
  var reviewsAllOffEl = $("reviewsAllOff");
  var targetBranchEl = $("targetBranch");
  var branchCmdsEl = $("branchCmds");
  var branchCmdPreEl = $("branchCmdPre");
  var branchCopyBtnEl = $("branchCopyBtn");
  var branchCmdStatusEl = $("branchCmdStatus");
  var navLiveBtnEl = $("navLive");
  var liveEmptyEl = $("liveEmpty");
  var liveBodyEl = $("liveBody");
  var liveStateEl = $("liveState");
  var liveRunIdEl = $("liveRunId");
  var liveElapsedEl = $("liveElapsed");
  var liveArgvEl = $("liveArgv");
  var livePauseBtnEl = $("livePauseBtn");
  var liveFinishBtnEl = $("liveFinishBtn");
  var liveStopBtnEl = $("liveStopBtn");
  var liveBackBtnEl = $("liveBackBtn");
  var liveStatusEl = $("liveStatus");
  var liveAgentsBodyEl = $("liveAgentsBody");
  var liveCountsEl = $("liveCounts");
  var liveReviewListEl = $("liveReviewList");
  var liveFeedEl = $("liveFeed");
  var liveFeedAllBtnEl = $("liveFeedAllBtn");
  var liveFeedErrBtnEl = $("liveFeedErrBtn");
  var liveFeedPauseBtnEl = $("liveFeedPauseBtn");
  var reviewsEmptyEl = $("reviewsEmpty");
  var reviewCountEl = $("reviewCount");

  var detailEmptyEl = $("detailEmpty");
  var detailBodyEl = $("detailBody");
  var detailNameEl = $("detailName");
  var detailSummaryEl = $("detailSummary");
  var detailDescEl = $("detailDesc");
  var detailOriginEl = $("detailOrigin");
  var detailSetsEl = $("detailSets");
  var promptPreviewBtnEl = $("promptPreviewBtn");
  var promptCopyBtnEl = $("promptCopyBtn");
  var promptOutputEl = $("promptOutput");
  var promptStatusEl = $("promptStatus");

  var agentRowsEl = $("agentRows");
  var agentsEmptyEl = $("agentsEmpty");
  var continueSessionsEl = $("continueSessions");

  var jobsEl = $("jobs");
  var jobsDecEl = $("jobsDec");
  var jobsIncEl = $("jobsInc");
  var jobsHintEl = $("jobsHint");
  var jobsTargetEl = $("jobsTarget");
  var timeoutEl = $("timeout");
  var runtimeEl = $("runtime");
  var tokenBudgetEl = $("tokenBudget");
  var retriesEl = $("retries");
  var maxLoopsEl = $("maxLoops");
  var seedEl = $("seed");
  var maxReviewsEl = $("maxReviews");
  var onceEl = $("once");
  var commitEl = $("commit");
  var pushEl = $("push");
  var mergeIntoEl = $("mergeInto");
  var stackedEl = $("stacked");
  var prBaseEl = $("prBase");
  var pushRemoteEl = $("pushRemote");
  var usageCmdEl = $("usageCmd");
  var usageLimitEl = $("usageLimit");
  var promptDirEl = $("promptDir");
  var appendEl = $("append");
  var pathsEl = $("paths");
  var excludeEl = $("exclude");

  var yoloEl = $("yolo");
  var yesEl = $("yes");
  var resolveConflictsEl = $("resolveConflicts");
  var noSandboxEl = $("noSandbox");
  var sandboxWriteEl = $("sandboxWrite");

  var quietEl = $("quiet");
  var rawEl = $("raw");
  var streamEl = $("stream");
  var logFileEl = $("logFile");
  var keepRunsEl = $("keepRuns");
  var semcodeEl = $("semcode");

  var argvPreviewEl = $("argvPreview");
  var blockedMsgEl = $("blockedMsg");
  var launchBtnEl = $("launchBtn");
  var dryRunBtnEl = $("dryRunBtn");
  var footerStatusEl = $("footerStatus");
  var resultPanelEl = $("resultPanel");
  var resultTitleEl = $("resultTitle");
  var resultOutputEl = $("resultOutput");
  var resultCloseEl = $("resultClose");

  var currentDirty = false;
  var currentCpus = 0;
  var fileSignalName = "gauntlet";
  var serverBlocked = "";
  var configLoaded = false;
  var configFailed = false;
  var currentBranch = "";
  var currentConfigDir = "";
  var lastPreviewArgv = [];
  var launchBusy = false;
  var previewTimer = null;
  var previewSeq = 0;
  var reviewEntries = [];
  var reviewGroupsState = [];
  var agentRowsState = [];
  var selectedEntry = null;
  var pendingSuggestions = [];
  var pendingSuggestionChecks = [];
  var hasLoadedReviews = false;

  function parseIntOr(value, fallback) {
    var n = parseInt(String(value), 10);
    return isNaN(n) ? fallback : n;
  }

  function parseCommaList(value) {
    var out = [];
    var parts = String(value == null ? "" : value).split(",");
    for (var i = 0; i < parts.length; i++) {
      var s = parts[i].trim();
      if (s) { out.push(s); }
    }
    return out;
  }

  function parseList(value) {
    var out = [];
    var parts = String(value == null ? "" : value).split(/[\s,]+/);
    for (var i = 0; i < parts.length; i++) {
      var s = parts[i].trim();
      if (s) { out.push(s); }
    }
    return out;
  }

  function parseLines(value) {
    var out = [];
    var parts = String(value == null ? "" : value).split(/\r?\n/);
    for (var i = 0; i < parts.length; i++) {
      var s = parts[i].trim();
      if (s) { out.push(s); }
    }
    return out;
  }

  // Best-effort Unicode fold for the review filter: strip combining marks
  // after NFD decomposition, then case-fold. Covers accented Latin names;
  // scripts without decomposition still match byte-for-byte after folding.
  function fold(value) {
    var s = String(value == null ? "" : value);
    try {
      s = s.normalize("NFD").replace(/[\u0300-\u036f]/g, "");
    } catch (e) { /* normalize unavailable: filter on the raw string */ }
    return s.toLowerCase();
  }

  function showError(message) {
    errorTextEl.textContent = message;
    errorBannerEl.hidden = false;
  }

  function hideError() {
    errorTextEl.textContent = "";
    errorBannerEl.hidden = true;
  }

  function apiFetch(path, options) {
    return fetch(path, options).then(function (res) {
      return res.json().then(function (body) {
        if (!body || typeof body.code !== "number") {
          if (!res.ok) {
            throw new Error("Request failed (" + res.status + ")");
          }
          return body;
        }
        if (body.code !== 0) {
          var err = new Error(body.msg || ("Request failed (" + res.status + ")"));
          err.code = body.code;
          err.status = res.status;
          err.data = body.data;
          throw err;
        }
        return body.data;
      }, function () {
        throw new Error("Request failed (" + res.status + ")");
      });
    });
  }

  function apiGet(path) {
    return apiFetch(path, { method: "GET" });
  }

  function apiPost(path, payload) {
    return apiFetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload)
    });
  }

  function clampJobs(n) {
    var v = isNaN(n) ? 1 : n;
    if (v < 1) { v = 1; }
    if (currentCpus > 0 && v > currentCpus) { v = currentCpus; }
    return v;
  }

  function clientBlockedText() {
    if (live && live.running) {
      return "A run is already in progress: open Live to watch, pause, or stop it.";
    }
    if (targetBranchEl.value) {
      return "Target branch " + targetBranchEl.value + " is not checked out here — run the commands in Run → Target branch, or switch back to the current checkout to launch in the browser.";
    }
    var jobs = parseIntOr(jobsEl.value, 1);
    if (currentDirty && jobs > 1 && !stackedEl.checked) {
      return "Working tree is dirty and jobs is " + jobs + ": parallel runs need a clean tree. " +
        "Set jobs to 1, commit or stash your changes, or enable stacked PRs.";
    }
    return "";
  }

  function effectiveBlockedText() {
    return serverBlocked || clientBlockedText();
  }

  function renderBlocked() {
    var text = effectiveBlockedText();
    if (!configLoaded && !text) {
      text = configFailed
        ? "Configuration did not load: fix the directory above and choose Reload config."
        : "Loading configuration…";
    }
    blockedMsgEl.textContent = text;
    blockedMsgEl.hidden = !text;
    launchBtnEl.disabled = !!text || launchBusy;
  }

  function collectState() {
    var seedText = seedEl.value.trim();
    var seedValue = null;
    if (seedText !== "") {
      // --seed is a uint64 and a JS number is exact only to 2^53: parseInt
      // would round a larger seed and the run would replay a different one.
      // BigInt reads every digit, and the decimal string carries it exactly
      // (the server takes a number or a string for this field). Text BigInt
      // refuses is sent as typed, so the server's parse is what reports why.
      try {
        seedValue = BigInt(seedText).toString();
      } catch (e) {
        seedValue = seedText;
      }
    }
    var selectedAgents = [];
    for (var i = 0; i < agentRowsState.length; i++) {
      var row = agentRowsState[i];
      if (row.includeEl.checked) {
        selectedAgents.push({
          tool: row.tool,
          model: row.modelEl.value.trim(),
          effort: row.effortEl.value.trim()
        });
      }
    }
    var selectedReviews = [];
    for (var j = 0; j < reviewEntries.length; j++) {
      if (reviewEntries[j].toggleEl.checked) {
        selectedReviews.push(reviewEntries[j].review.name);
      }
    }
    return {
      dir: dirInputEl.value.trim(),
      promptDir: promptDirEl.value.trim(),
      selectedReviews: selectedReviews,
      suggestOn: suggestOnEl.checked,
      suggestAgent: suggestAgentEl.value,
      suggestTimeout: suggestTimeoutEl.value.trim(),
      exclude: parseList(excludeEl.value),
      append: appendEl.value,
      paths: parseCommaList(pathsEl.value),
      maxReviews: parseIntOr(maxReviewsEl.value, 0),
      selectedAgents: selectedAgents,
      continueSessions: continueSessionsEl.checked,
      jobs: clampJobs(parseIntOr(jobsEl.value, 1)),
      jobsTarget: jobsTargetEl.value.trim(),
      timeout: timeoutEl.value.trim(),
      runtime: runtimeEl.value.trim(),
      tokenBudget: parseIntOr(tokenBudgetEl.value, 0),
      retries: retriesEl.value.trim() === "" ? null : parseIntOr(retriesEl.value, 0),
      once: onceEl.checked,
      maxLoops: parseIntOr(maxLoopsEl.value, 0),
      seed: seedValue,
      commit: commitEl.checked,
      push: pushEl.checked,
      mergeInto: mergeIntoEl.value,
      stacked: stackedEl.checked,
      prBase: prBaseEl.value.trim(),
      pushRemote: pushRemoteEl.value.trim(),
      resolveConflicts: resolveConflictsEl.checked,
      yolo: yoloEl.checked,
      yes: yesEl.checked,
      noSandbox: noSandboxEl.checked,
      sandboxWrite: parseLines(sandboxWriteEl.value),
      keepRuns: keepRunsEl.value.trim() === "" ? null : parseIntOr(keepRunsEl.value, 0),
      semcode: semcodeEl.checked,
      usageCmd: usageCmdEl.value.trim(),
      usageLimit: parseFloat(usageLimitEl.value) || 0,
      logFile: logFileEl.value.trim(),
      quiet: quietEl.checked,
      raw: rawEl.checked,
      stream: streamEl.checked
    };
  }

  function scheduleArgvPreview() {
    renderBlocked();
    if (previewTimer) { clearTimeout(previewTimer); }
    previewTimer = setTimeout(refreshArgvPreview, 300);
  }

  function refreshArgvPreview() {
    var seq = ++previewSeq;
    var state;
    try {
      state = collectState();
    } catch (e) {
      return;
    }
    apiPost("/api/v1/runs/argv", { state: state }).then(function (data) {
      if (seq !== previewSeq) { return; }
      var argv = (data && data.argv) || [];
      lastPreviewArgv = argv;
      renderBranchCommands();
      argvPreviewEl.textContent = "gauntlet " + argv.join(" ");
      serverBlocked = (data && data.blocked) || "";
      renderBlocked();
    }, function (err) {
      if (seq !== previewSeq) { return; }
      argvPreviewEl.textContent = "gauntlet ";
      serverBlocked = err && err.message ? err.message : "Command preview failed.";
      renderBlocked();
    });
  }

  function loadMeta() {
    return apiGet("/api/v1/meta").then(function (data) {
      if (data && data.version) {
        metaVersionEl.textContent = String(data.version);
      } else {
        metaVersionEl.textContent = "n/a";
      }
      if (data && data.protocol_version) {
        protocolVersionEl.textContent = "protocol " + String(data.protocol_version);
        protocolVersionEl.hidden = false;
      } else {
        protocolVersionEl.textContent = "";
        protocolVersionEl.hidden = true;
      }
      if (data && data.dir && !dirInputEl.value.trim()) {
        dirInputEl.value = String(data.dir);
      }
    }, function (err) {
      metaVersionEl.textContent = "n/a";
      showError("Could not load server info: " + (err && err.message ? err.message : "request failed"));
    });
  }

  function loadConfig() {
    var dir = dirInputEl.value.trim();
    var qs = dir ? "?dir=" + encodeURIComponent(dir) : "";
    configFailed = false;
    renderBlocked();
    reloadConfigEl.disabled = true;
    reloadConfigEl.textContent = "Loading...";
    if (reviewsLoadingEl) {
      reviewsLoadingEl.hidden = false;
      reviewsLoadingEl.textContent = "Loading reviews…";
    }
    return apiGet("/api/v1/config" + qs).then(function (data) {
      applyConfig(data || {});
      hideError();
    }, function (err) {
      configFailed = true;
      if (reviewsLoadingEl) {
        reviewsLoadingEl.textContent = "Could not load reviews. Fix the directory above and choose Reload config.";
      }
      showError("Could not load configuration: " + (err && err.message ? err.message : "request failed"));
    }).then(function () {
      reloadConfigEl.disabled = false;
      reloadConfigEl.textContent = "Reload config";
      renderBlocked();
    });
  }

  function shellQuote(s) {
    s = String(s);
    if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(s)) { return s; }
    return "'" + s.replace(/'/g, "'\\''") + "'";
  }

  function branchWorktreePath(dir, branch) {
    var slug = String(branch).replace(/[^A-Za-z0-9._-]+/g, "-");
    return String(dir).replace(/\/+$/, "") + "-web-" + slug;
  }

  // Target-branch helper: gauntlet has no review-a-branch-ref mode (it
  // reviews the checked-out tree; --jobs-target only picks the landing
  // branch), so a non-current target shows the exact worktree + gauntlet
  // commands for the operator to run instead of silently launching
  // against the wrong checkout.
  function renderBranchCommands() {
    var branch = targetBranchEl.value;
    if (!branch) {
      branchCmdsEl.hidden = true;
      branchCmdPreEl.textContent = "";
      return;
    }
    var dir = dirInputEl.value.trim() || currentConfigDir;
    var wt = branchWorktreePath(dir, branch);
    var argv = lastPreviewArgv.slice();
    var replaced = false;
    for (var i = 0; i + 1 < argv.length; i++) {
      if (argv[i] === "-C") { argv[i + 1] = wt; replaced = true; break; }
    }
    if (!replaced) { argv = ["-C", wt].concat(argv); }
    branchCmdPreEl.textContent =
      "git -C " + shellQuote(dir) + " worktree add " + shellQuote(wt) + " " + shellQuote(branch) + "\n" +
      "gauntlet " + argv.map(shellQuote).join(" ");
    branchCmdsEl.hidden = false;
    branchCmdStatusEl.textContent = "";
  }

  function buildTargetBranches(cfg) {
    var preserved = targetBranchEl.value;
    currentBranch = cfg.branch ? String(cfg.branch) : "";
    targetBranchEl.textContent = "";
    var cur = document.createElement("option");
    cur.value = "";
    cur.textContent = currentBranch ? "Current checkout (" + currentBranch + ")" : "Current checkout (detached HEAD)";
    targetBranchEl.appendChild(cur);
    var branches = cfg.branches || [];
    for (var i = 0; i < branches.length; i++) {
      var opt = document.createElement("option");
      opt.value = String(branches[i]);
      opt.textContent = String(branches[i]);
      targetBranchEl.appendChild(opt);
    }
    var restored = false;
    if (preserved) {
      for (var m = 0; m < targetBranchEl.options.length; m++) {
        if (targetBranchEl.options[m].value === preserved) {
          targetBranchEl.value = preserved;
          restored = true;
          break;
        }
      }
    }
    if (!restored) { targetBranchEl.value = ""; }
    renderBranchCommands();
  }

  function applyConfig(cfg) {
    if (cfg.dir) { dirInputEl.value = String(cfg.dir); currentConfigDir = String(cfg.dir); }
    promptDirEl.placeholder = cfg.promptDir ? String(cfg.promptDir) : "";
    if (cfg.defaults && cfg.defaults.timeout) {
      timeoutEl.placeholder = String(cfg.defaults.timeout);
    }
    if (cfg.defaults && cfg.defaults.suggestTimeout) {
      suggestTimeoutEl.placeholder = String(cfg.defaults.suggestTimeout);
    }
    if (cfg.defaults && cfg.defaults.retries != null) {
      retriesEl.placeholder = String(cfg.defaults.retries);
    }
    if (cfg.defaults && cfg.defaults.keepRuns != null) {
      keepRunsEl.placeholder = String(cfg.defaults.keepRuns);
    }
    currentCpus = cfg.cpus ? parseIntOr(cfg.cpus, 0) : 0;
    if (currentCpus > 0) {
      jobsEl.max = String(currentCpus);
      jobsHintEl.textContent = "Maximum " + currentCpus + " (CPUs).";
    } else {
      jobsEl.removeAttribute("max");
      jobsHintEl.textContent = "";
    }
    jobsEl.value = String(clampJobs(parseIntOr(jobsEl.value, 1)));
    currentDirty = !!cfg.dirty;

    var infoParts = [];
    if (cfg.branch) { infoParts.push("branch " + String(cfg.branch)); }
    infoParts.push(currentDirty ? "working tree dirty" : "working tree clean");
    if (currentCpus > 0) { infoParts.push(currentCpus + " CPUs"); }
    var warnings = (cfg.warnings || []).map(String);
    if (warnings.length) {
      infoParts.push(warnings.length + (warnings.length === 1 ? " config warning" : " config warnings"));
    }
    configInfoEl.textContent = infoParts.join(" · ");
    // The warnings are the reason a review may be missing or overridden, so
    // they are shown as text: a title tooltip is hover-only, and the CLI
    // prints the same lines to stderr.
    configWarningsEl.textContent = "";
    for (var w = 0; w < warnings.length; w++) {
      var warningEl = document.createElement("li");
      warningEl.textContent = warnings[w];
      configWarningsEl.appendChild(warningEl);
    }
    configWarningsEl.hidden = warnings.length === 0;

    buildSuggestOptions(cfg);
    buildAgents(cfg);
    buildReviews(cfg);
    buildMergeInto(cfg);
    buildTargetBranches(cfg);
    updateSuggestPreviewState();
    serverBlocked = "";
    configLoaded = true;
    if (reviewsLoadingEl) { reviewsLoadingEl.hidden = true; }
    scheduleArgvPreview();
  }

  function buildSuggestOptions(cfg) {
    var preserved = suggestAgentEl.value;
    var agents = cfg.agents || [];
    suggestAgentEl.textContent = "";
    function addOption(value, label) {
      for (var i = 0; i < suggestAgentEl.options.length; i++) {
        if (suggestAgentEl.options[i].value === value) { return; }
      }
      var opt = document.createElement("option");
      opt.value = value;
      opt.textContent = label;
      suggestAgentEl.appendChild(opt);
    }
    addOption("", "Default");
    fileSignalName = (cfg.suggest && cfg.suggest.fileSignalName)
      ? String(cfg.suggest.fileSignalName) : "gauntlet";
    addOption(fileSignalName, fileSignalName);
    var labels = (cfg.suggest && cfg.suggest.agents) || [];
    for (var k = 0; k < labels.length; k++) {
      var entry = labels[k];
      var labelText = "";
      var valueText = "";
      if (typeof entry === "string") {
        labelText = entry;
        valueText = entry;
        for (var a = 0; a < agents.length; a++) {
          if (agents[a].label === entry && agents[a].tool) {
            valueText = String(agents[a].tool);
            break;
          }
        }
      } else if (entry && typeof entry === "object") {
        labelText = String(entry.label || entry.tool || "");
        valueText = String(entry.tool || entry.label || "");
      }
      if (labelText) { addOption(valueText, labelText); }
    }
    var restored = false;
    if (preserved) {
      for (var m = 0; m < suggestAgentEl.options.length; m++) {
        if (suggestAgentEl.options[m].value === preserved) {
          suggestAgentEl.value = preserved;
          restored = true;
          break;
        }
      }
    }
    if (!restored) { suggestAgentEl.value = ""; }
  }

  function updateSuggestPreviewState() {
    // The default suggester (empty value) IS the file-signal suggester,
    // so previewing is available before anything is selected.
    var isFileSignal = suggestAgentEl.value === "" || suggestAgentEl.value === fileSignalName;
    suggestPreviewBtnEl.disabled = !isFileSignal;
    if (isFileSignal) {
      suggestNoteEl.hidden = true;
    } else {
      suggestNoteEl.hidden = false;
      suggestNoteEl.textContent = "Agent suggesters run at launch; preview uses file signals.";
    }
  }

  function buildAgents(cfg) {
    var previous = {};
    for (var i = 0; i < agentRowsState.length; i++) {
      var prev = agentRowsState[i];
      previous[prev.tool] = {
        include: prev.includeEl.checked,
        model: prev.modelEl.value,
        effort: prev.effortEl.value
      };
    }
    agentRowsState = [];
    agentRowsEl.textContent = "";
    var agents = cfg.agents || [];
    for (var idx = 0; idx < agents.length; idx++) {
      var agent = agents[idx];
      var tool = agent.tool ? String(agent.tool) : "";
      var label = agent.label ? String(agent.label) : "";
      var prior = previous[tool] || null;

      var row = document.createElement("div");
      row.className = "agent-row";

      var includeLabel = document.createElement("label");
      includeLabel.className = "check-label";
      var includeEl = document.createElement("input");
      includeEl.type = "checkbox";
      includeEl.checked = prior ? prior.include : true;
      includeEl.setAttribute("aria-label", "Include agent " + (tool || label || "agent"));
      var includeText = document.createElement("span");
      includeText.textContent = "Include";
      includeLabel.appendChild(includeEl);
      includeLabel.appendChild(includeText);
      row.appendChild(includeLabel);

      var identity = document.createElement("div");
      identity.className = "agent-id";
      var toolEl = document.createElement("span");
      toolEl.className = "agent-tool";
      toolEl.textContent = tool || label || "n/a";
      identity.appendChild(toolEl);
      if (label && label !== tool) {
        var labelEl = document.createElement("span");
        labelEl.className = "agent-label";
        labelEl.textContent = label;
        identity.appendChild(labelEl);
      }
      if (agent.custom) {
        var badgeEl = document.createElement("span");
        badgeEl.className = "badge";
        badgeEl.textContent = "custom";
        identity.appendChild(badgeEl);
      }
      row.appendChild(identity);

      var modelField = document.createElement("div");
      modelField.className = "field";
      var modelLabel = document.createElement("label");
      modelLabel.htmlFor = "agentModel" + idx;
      modelLabel.textContent = "Model";
      var modelEl = document.createElement("input");
      modelEl.type = "text";
      modelEl.id = "agentModel" + idx;
      modelEl.className = "agent-model-input";
      modelEl.autocomplete = "off";
      modelEl.spellcheck = false;
      modelEl.value = prior ? prior.model : "";
      modelField.appendChild(modelLabel);
      modelField.appendChild(modelEl);
      row.appendChild(modelField);

      var effortField = document.createElement("div");
      effortField.className = "field";
      var effortLabel = document.createElement("label");
      effortLabel.htmlFor = "agentEffort" + idx;
      effortLabel.textContent = "Effort";
      var effortEl = document.createElement("input");
      effortEl.type = "text";
      effortEl.id = "agentEffort" + idx;
      effortEl.className = "agent-effort-input";
      effortEl.autocomplete = "off";
      effortEl.spellcheck = false;
      effortEl.value = prior ? prior.effort : "";
      effortField.appendChild(effortLabel);
      effortField.appendChild(effortEl);
      row.appendChild(effortField);

      var hasTemplate = !!(agent.argvTemplate && agent.argvTemplate.length);
      if (hasTemplate || agent.custom) {
        var templateWrap = document.createElement("div");
        templateWrap.className = "agent-template";
        var templateLabel = document.createElement("span");
        templateLabel.className = "template-label";
        templateLabel.textContent = "Argv template";
        var templateCode = document.createElement("code");
        templateCode.textContent = hasTemplate ? agent.argvTemplate.join(" ") : "n/a";
        templateWrap.appendChild(templateLabel);
        templateWrap.appendChild(templateCode);
        row.appendChild(templateWrap);
      }

      agentRowsEl.appendChild(row);
      agentRowsState.push({
        tool: tool,
        includeEl: includeEl,
        modelEl: modelEl,
        effortEl: effortEl
      });
    }
    agentsEmptyEl.hidden = agents.length > 0;
  }

  function buildMergeInto(cfg) {
    var preserved = mergeIntoEl.value;
    mergeIntoEl.textContent = "";
    var stay = document.createElement("option");
    stay.value = "";
    stay.textContent = "Stay on current branch";
    mergeIntoEl.appendChild(stay);
    var branches = cfg.branches || [];
    for (var i = 0; i < branches.length; i++) {
      var opt = document.createElement("option");
      opt.value = String(branches[i]);
      opt.textContent = String(branches[i]);
      mergeIntoEl.appendChild(opt);
    }
    var restored = false;
    if (preserved) {
      for (var j = 0; j < mergeIntoEl.options.length; j++) {
        if (mergeIntoEl.options[j].value === preserved) {
          mergeIntoEl.value = preserved;
          restored = true;
          break;
        }
      }
    }
    if (!restored) { mergeIntoEl.value = ""; }
  }

  function updateGroupState(group) {
    var on = 0;
    for (var i = 0; i < group.rows.length; i++) {
      if (group.rows[i].toggleEl.checked) { on++; }
    }
    group.checkboxEl.checked = group.rows.length > 0 && on === group.rows.length;
    group.checkboxEl.indeterminate = on > 0 && on < group.rows.length;
    group.countEl.textContent = on + " of " + group.rows.length + " on";
  }

  function updateReviewCount() {
    var on = 0;
    for (var i = 0; i < reviewEntries.length; i++) {
      if (reviewEntries[i].toggleEl.checked) { on++; }
    }
    reviewCountEl.textContent = on + " of " + reviewEntries.length + " reviews on";
  }

  function refreshAllGroupStates() {
    for (var i = 0; i < reviewGroupsState.length; i++) {
      updateGroupState(reviewGroupsState[i]);
    }
    updateReviewCount();
  }

  function filterActive() {
    return fold(reviewFilterEl.value.trim()) !== "";
  }

  // Semantic match: a curated phrase containing the whole query wins
  // outright; otherwise every query token must appear somewhere in the
  // review's folded haystack (name, summary, goal, sets, keywords,
  // phrases, layman line). Token order and extra words do not matter.
  function semanticMatch(entry, tokens, joined) {
    if (entry.phraseFolds) {
      for (var i = 0; i < entry.phraseFolds.length; i++) {
        if (entry.phraseFolds[i].indexOf(joined) !== -1) { return true; }
      }
    }
    for (var t = 0; t < tokens.length; t++) {
      if (entry.searchFold.indexOf(tokens[t]) === -1) { return false; }
    }
    return true;
  }

  function renderGroupOpen(gs) {
    gs.rowsEl.hidden = !gs.open && !filterActive();
    gs.nameEl.textContent = (gs.open ? "▾ " : "▸ ") + gs.name;
    gs.nameEl.setAttribute("aria-expanded", gs.rowsEl.hidden ? "false" : "true");
  }

  function applyFilter() {
    var rawQuery = fold(reviewFilterEl.value.trim());
    var tokens = rawQuery ? rawQuery.split(/\s+/).filter(Boolean) : [];
    var anyVisible = false;
    for (var g = 0; g < reviewGroupsState.length; g++) {
      var group = reviewGroupsState[g];
      var visible = 0;
      for (var r = 0; r < group.rows.length; r++) {
        var entry = group.rows[r];
        var show = tokens.length === 0 || semanticMatch(entry, tokens, rawQuery);
        entry.rowEl.hidden = !show;
        if (show) { visible++; anyVisible = true; }
      }
      group.el.hidden = tokens.length > 0 && visible === 0;
      renderGroupOpen(group);
    }
    reviewsEmptyEl.hidden = !(reviewGroupsState.length > 0 && !anyVisible);
  }

  // All on/off: with a filter active it applies to the matches only
  // (rows the filter left visible), otherwise to every review.
  function setAllReviews(on) {
    var filtering = filterActive();
    for (var i = 0; i < reviewEntries.length; i++) {
      var entry = reviewEntries[i];
      if (!filtering || !entry.rowEl.hidden) { entry.toggleEl.checked = on; }
    }
    refreshAllGroupStates();
    scheduleArgvPreview();
  }

  function clearSelection() {
    selectedEntry = null;
    for (var i = 0; i < reviewEntries.length; i++) {
      reviewEntries[i].rowEl.classList.remove("selected");
    }
    detailBodyEl.hidden = true;
    detailEmptyEl.hidden = false;
  }

  function selectReview(entry) {
    selectedEntry = entry;
    for (var gi = 0; gi < reviewGroupsState.length; gi++) {
      var gs = reviewGroupsState[gi];
      if (gs.rows.indexOf(entry) !== -1) {
        gs.open = true;
        renderGroupOpen(gs);
        break;
      }
    }
    for (var i = 0; i < reviewEntries.length; i++) {
      reviewEntries[i].rowEl.classList.toggle("selected", reviewEntries[i] === entry);
    }
    var review = entry.review || {};
    detailNameEl.textContent = review.name ? String(review.name) : "n/a";
    detailSummaryEl.textContent = review.summary ? String(review.summary) : "n/a";
    detailDescEl.textContent = review.desc ? String(review.desc) : "n/a";
    detailOriginEl.textContent = review.origin ? String(review.origin) : "n/a";
    detailSetsEl.textContent = (review.sets && review.sets.length)
      ? review.sets.join(", ") : "n/a";
    promptOutputEl.textContent = "";
    promptOutputEl.hidden = true;
    promptCopyBtnEl.disabled = true;
    promptStatusEl.textContent = "";
    detailBodyEl.hidden = false;
    detailEmptyEl.hidden = true;
  }

  function buildReviews(cfg) {
    var previousSelection = {};
    if (hasLoadedReviews) {
      for (var p = 0; p < reviewEntries.length; p++) {
        previousSelection[reviewEntries[p].review.name] = reviewEntries[p].toggleEl.checked;
      }
    }
    var rememberedName = selectedEntry ? selectedEntry.review.name : "";
    reviewEntries = [];
    reviewGroupsState = [];
    selectedEntry = null;
    reviewGroupsEl.textContent = "";

    var groups = cfg.reviewGroups || [];
    for (var gi = 0; gi < groups.length; gi++) {
      var groupData = groups[gi];
      var groupName = groupData.name ? String(groupData.name) : "n/a";

      var groupEl = document.createElement("div");
      groupEl.className = "review-group";
      var headEl = document.createElement("div");
      headEl.className = "group-head";

      var toggleLabel = document.createElement("label");
      toggleLabel.className = "group-toggle";
      var groupCheckbox = document.createElement("input");
      groupCheckbox.type = "checkbox";
      groupCheckbox.setAttribute("aria-label", "Toggle all reviews in group " + groupName);
      var toggleAllText = document.createElement("span");
      toggleAllText.textContent = "Toggle all";
      toggleLabel.appendChild(groupCheckbox);
      toggleLabel.appendChild(toggleAllText);
      headEl.appendChild(toggleLabel);

      // The group name is the only way into a group's rows, so it is a real
      // button inside its heading: a clickable h3 has no key of its own, and a
      // keyboard user could never reach a single review in a collapsed group.
      var nameHeading = document.createElement("h3");
      nameHeading.className = "group-name";
      var nameEl = document.createElement("button");
      nameEl.type = "button";
      nameEl.className = "group-name-btn";
      nameEl.setAttribute("aria-label", groupName);
      nameEl.setAttribute("aria-expanded", "false");
      nameEl.textContent = "▸ " + groupName;
      nameHeading.appendChild(nameEl);
      headEl.appendChild(nameHeading);

      var countEl = document.createElement("span");
      countEl.className = "group-count";
      headEl.appendChild(countEl);
      groupEl.appendChild(headEl);

      var rowsEl = document.createElement("div");
      rowsEl.className = "group-rows";
      rowsEl.hidden = true;
      groupEl.appendChild(rowsEl);

      var groupState = {
        name: groupName,
        el: groupEl,
        checkboxEl: groupCheckbox,
        countEl: countEl,
        nameEl: nameEl,
        rowsEl: rowsEl,
        open: false,
        rows: []
      };
      reviewGroupsState.push(groupState);

      nameEl.addEventListener("click", function (gs) {
        return function () {
          gs.open = !gs.open;
          renderGroupOpen(gs);
        };
      }(groupState));

      groupCheckbox.addEventListener("change", function (gs) {
        return function () {
          var value = gs.checkboxEl.checked;
          for (var i = 0; i < gs.rows.length; i++) {
            gs.rows[i].toggleEl.checked = value;
          }
          updateGroupState(gs);
          updateReviewCount();
        };
      }(groupState));

      var reviews = groupData.reviews || [];
      for (var ri = 0; ri < reviews.length; ri++) {
        var review = reviews[ri];
        var reviewName = review.name ? String(review.name) : "";

        var rowEl = document.createElement("div");
        rowEl.className = "review-row";

        var switchLabel = document.createElement("label");
        switchLabel.className = "switch";
        var toggleEl = document.createElement("input");
        toggleEl.type = "checkbox";
        toggleEl.setAttribute("role", "switch");
        toggleEl.setAttribute("aria-label", "Toggle review " + reviewName);
        toggleEl.checked = hasLoadedReviews && previousSelection.hasOwnProperty(reviewName)
          ? previousSelection[reviewName] : true;
        switchLabel.appendChild(toggleEl);
        rowEl.appendChild(switchLabel);

        var textEl = document.createElement("div");
        textEl.className = "review-text";
        // Focusable and activated by Enter/Space, so it has to say what it
        // is: a bare focusable div is announced as nothing and the key
        // handler is a behaviour no assistive tech can name.
        textEl.setAttribute("tabindex", "0");
        textEl.setAttribute("role", "button");
        var nameSpan = document.createElement("span");
        nameSpan.className = "review-name";
        nameSpan.textContent = reviewName || "n/a";
        var summarySpan = document.createElement("span");
        summarySpan.className = "review-summary";
        summarySpan.textContent = review.summary ? String(review.summary) : "n/a";
        textEl.appendChild(nameSpan);
        textEl.appendChild(summarySpan);
        rowEl.appendChild(textEl);

        var metaEl = document.createElement("span");
        metaEl.className = "review-meta";
        if (review.origin) {
          var originBadge = document.createElement("span");
          originBadge.className = "badge";
          originBadge.textContent = String(review.origin);
          metaEl.appendChild(originBadge);
        }
        var sets = review.sets || [];
        for (var si = 0; si < sets.length; si++) {
          var chip = document.createElement("span");
          chip.className = "chip";
          chip.textContent = String(sets[si]);
          metaEl.appendChild(chip);
        }
        rowEl.appendChild(metaEl);

        var haystack = [
          groupName, reviewName,
          review.summary ? String(review.summary) : "",
          review.desc ? String(review.desc) : "",
          (review.sets || []).join(" "),
          (review.keywords || []).join(" "),
          (review.phrases || []).join(" "),
          review.layman ? String(review.layman) : ""
        ].join(" ");
        var entry = {
          review: review,
          groupName: groupName,
          toggleEl: toggleEl,
          rowEl: rowEl,
          textEl: textEl,
          searchText: haystack,
          searchFold: fold(haystack),
          phraseFolds: (review.phrases || []).map(function (p) { return fold(String(p)); })
        };
        reviewEntries.push(entry);
        groupState.rows.push(entry);

        toggleEl.addEventListener("change", function (gs) {
          return function () {
            updateGroupState(gs);
            updateReviewCount();
          };
        }(groupState));

        rowEl.addEventListener("click", function (en) {
          return function (ev) {
            if (ev.target && ev.target.closest &&
                ev.target.closest("input, label, button, select, textarea, a")) {
              return;
            }
            selectReview(en);
          };
        }(entry));

        textEl.addEventListener("keydown", function (en) {
          return function (ev) {
            if (ev.key === "Enter" || ev.key === " ") {
              ev.preventDefault();
              selectReview(en);
            }
          };
        }(entry));

        rowsEl.appendChild(rowEl);
      }

      renderGroupOpen(groupState);
      updateGroupState(groupState);
      reviewGroupsEl.appendChild(groupEl);
    }

    hasLoadedReviews = true;
    updateReviewCount();
    applyFilter();

    if (rememberedName) {
      for (var q = 0; q < reviewEntries.length; q++) {
        if (reviewEntries[q].review.name === rememberedName) {
          selectReview(reviewEntries[q]);
          break;
        }
      }
    }
    if (!selectedEntry) { clearSelection(); }
  }

  function showResult(title, text) {
    resultTitleEl.textContent = title;
    resultOutputEl.textContent = text;
    resultPanelEl.hidden = false;
    try {
      resultPanelEl.scrollIntoView({ block: "nearest" });
    } catch (e) { /* scrolling is a nicety, never a failure */ }
  }

  function loadPromptPreview() {
    if (!selectedEntry) { return; }
    // The response belongs to the review selected when Preview was pressed.
    // Selecting another row while it is in flight must not paint this
    // review's prompt under that one's name.
    var entry = selectedEntry;
    var state = collectState();
    var params = new URLSearchParams();
    params.set("name", String(selectedEntry.review.name || ""));
    params.set("dir", state.dir || "");
    params.set("prompt_dir", state.promptDir || "");
    params.set("timeout", state.timeout || "");
    params.set("yolo", state.yolo ? "1" : "0");
    params.set("paths", (state.paths || []).join(","));
    params.set("append", state.append || "");
    promptPreviewBtnEl.disabled = true;
    promptStatusEl.textContent = "Loading prompt...";
    apiGet("/api/v1/config/prompt?" + params.toString()).then(function (data) {
      if (selectedEntry !== entry) { return; }
      var prompt = data && data.prompt ? String(data.prompt) : "";
      promptOutputEl.textContent = prompt;
      promptOutputEl.hidden = !prompt;
      promptCopyBtnEl.disabled = !prompt;
      promptStatusEl.textContent = prompt ? "" : "No prompt returned.";
    }, function (err) {
      if (selectedEntry !== entry) { return; }
      promptOutputEl.textContent = "";
      promptOutputEl.hidden = true;
      promptCopyBtnEl.disabled = true;
      promptStatusEl.textContent = "Could not load prompt: " +
        (err && err.message ? err.message : "request failed");
    }).then(function () {
      promptPreviewBtnEl.disabled = false;
    });
  }

  function fallbackCopy(text) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    var ok = false;
    try { ok = document.execCommand("copy"); } catch (e) { ok = false; }
    document.body.removeChild(ta);
    return ok;
  }

  function copyPrompt() {
    var text = promptOutputEl.textContent || "";
    if (!text) { return; }
    function done(ok) {
      promptStatusEl.textContent = ok
        ? "Prompt copied."
        : "Copy failed - select the prompt text and copy it manually.";
    }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        done(true);
      }, function () {
        done(fallbackCopy(text));
      });
    } else {
      done(fallbackCopy(text));
    }
  }

  function previewSuggestions() {
    var state = collectState();
    suggestPreviewBtnEl.disabled = true;
    suggestStatusEl.textContent = "Loading suggestions...";
    apiPost("/api/v1/config/suggest-preview", {
      dir: state.dir,
      prompt_dir: state.promptDir,
      exclude: state.exclude || []
    }).then(function (data) {
      var suggestions = (data && data.suggestions) || [];
      pendingSuggestions = [];
      pendingSuggestionChecks = [];
      suggestListEl.textContent = "";
      for (var i = 0; i < suggestions.length; i++) {
        var suggestion = suggestions[i] || {};
        var name = suggestion.name ? String(suggestion.name) : "n/a";
        pendingSuggestions.push(name);
        var li = document.createElement("li");
        var includeEl = document.createElement("input");
        includeEl.type = "checkbox";
        includeEl.className = "suggestion-include";
        includeEl.checked = true;
        includeEl.setAttribute("aria-label", "Include " + name);
        pendingSuggestionChecks.push({ name: name, el: includeEl });
        li.appendChild(includeEl);
        var nameEl = document.createElement("span");
        nameEl.className = "suggestion-name";
        nameEl.textContent = name;
        li.appendChild(nameEl);
        if (suggestion.reason) {
          var reasonEl = document.createElement("span");
          reasonEl.className = "suggestion-reason";
          reasonEl.textContent = String(suggestion.reason);
          li.appendChild(reasonEl);
        }
        var weightEl = document.createElement("span");
        weightEl.className = "suggestion-weight";
        weightEl.textContent = "weight " +
          (suggestion.weight === null || suggestion.weight === undefined
            ? "n/a" : String(suggestion.weight));
        li.appendChild(weightEl);
        suggestListEl.appendChild(li);
      }
      suggestResultsEl.hidden = false;
      suggestApplyBtnEl.disabled = suggestions.length === 0;
      suggestStatusEl.textContent = suggestions.length ? ""
        : (data && data.error
          ? "No suggestions returned: " + String(data.error).slice(0, 300)
          : "No suggestions for this directory. The file-signal suggester reads project files — point the directory at a repository, then Reload config.");
    }, function (err) {
      pendingSuggestions = [];
      suggestResultsEl.hidden = true;
      suggestApplyBtnEl.disabled = true;
      suggestStatusEl.textContent = "Could not preview suggestions: " +
        (err && err.message ? err.message : "request failed");
    }).then(function () {
      updateSuggestPreviewState();
    });
  }

  function applySuggestions() {
    if (!pendingSuggestions.length) { return; }
    var wanted = {};
    for (var i = 0; i < pendingSuggestionChecks.length; i++) {
      if (pendingSuggestionChecks[i].el.checked) {
        wanted[pendingSuggestionChecks[i].name] = true;
      }
    }
    if (!Object.keys(wanted).length) {
      suggestStatusEl.textContent = "Tick at least one suggestion to apply.";
      return;
    }
    var switched = 0;
    for (var j = 0; j < reviewEntries.length; j++) {
      var entry = reviewEntries[j];
      if (wanted[entry.review.name] && !entry.toggleEl.checked) {
        entry.toggleEl.checked = true;
        switched++;
      }
    }
    refreshAllGroupStates();
    scheduleArgvPreview();
    suggestStatusEl.textContent = switched
      ? "Applied " + switched + (switched === 1 ? " suggestion." : " suggestions.")
      : "Suggested reviews are already on.";
  }

  // Live run panel: an SSE mirror of the TUI dashboard's event state,
  // plus pause/resume/finish/stop controls against the server's run.
  var live = null;
  var liveKindNames = ["Plain", "Tool", "Error", "Result", "Progress", "DiffAdd", "DiffDel", "DiffMeta", "Thinking"];

  function newLiveState() {
    return {
      es: null, pollTimer: null, tickTimer: null, renderTimer: null,
      argv: [], runId: "", running: false, finishing: false, paused: false,
      lastCode: null, startedAt: 0,
      lanes: {}, laneOrd: [], reviews: {}, reviewOrd: [], counts: {}, tokens: 0,
      feed: [], feedPaused: false, feedFilter: "all", stopArmed: false
    };
  }

  function ensureLive() {
    if (!live) { live = newLiveState(); }
    return live;
  }

  function fmtElapsed(ms) {
    if (!ms || ms < 0) { ms = 0; }
    var s = Math.floor(ms / 1000);
    var h = Math.floor(s / 3600);
    var m = Math.floor((s % 3600) / 60);
    var sec = s % 60;
    function p(n) { return (n < 10 ? "0" : "") + n; }
    return h > 0 ? h + ":" + p(m) + ":" + p(sec) : p(m) + ":" + p(sec);
  }

  function liveLaneKey(ev) {
    return (ev.agent || "") + "|" + (ev.dir || "");
  }

  function liveLane(ev) {
    var k = liveLaneKey(ev);
    if (!live.lanes[k]) {
      live.lanes[k] = {
        agent: ev.agent || "", dir: ev.dir || "", review: "", attempt: 0,
        start: 0, done: 0, failed: 0, tokens: 0, liveTokens: 0,
        rate: 0, lastTokens: 0, lastAt: 0
      };
      live.laneOrd.push(k);
    }
    return live.lanes[k];
  }

  function liveFailed(status) {
    return !!status && status !== "ok" && status !== "skipped" && status !== "interrupted";
  }

  function liveMarkReview(name, status, agent) {
    if (!name) { return; }
    if (!live.reviews[name]) {
      live.reviews[name] = { status: status, runs: 0, agent: agent || "" };
      live.reviewOrd.push(name);
    } else {
      live.reviews[name].status = status;
      if (agent) { live.reviews[name].agent = agent; }
    }
  }

  function liveKindName(k) {
    if (typeof k === "number") { return liveKindNames[k] || "Plain"; }
    return k ? String(k) : "Plain";
  }

  function pushLiveFeed(line) {
    live.feed.push(line);
    if (live.feed.length > 300) { live.feed.splice(0, live.feed.length - 300); }
    scheduleFeedRender();
  }

  var feedRenderTimer = null;
  function scheduleFeedRender() {
    if (!live || live.feedPaused || feedRenderTimer) { return; }
    feedRenderTimer = setTimeout(function () {
      feedRenderTimer = null;
      renderLiveFeed();
    }, 120);
  }

  function renderLiveFeed() {
    if (!live || live.feedPaused) { return; }
    liveFeedEl.textContent = "";
    for (var i = 0; i < live.feed.length; i++) {
      var line = live.feed[i];
      if (live.feedFilter === "err" && line.kind !== "Error" && line.kind !== "Result") { continue; }
      var li = document.createElement("li");
      var text = "";
      if (line.review) { text += line.review + " | "; }
      if (line.kind === "Error") { text += "! "; }
      text += line.text;
      if (line.repeat > 1) { text += " (x" + line.repeat + ")"; }
      li.textContent = text;
      liveFeedEl.appendChild(li);
    }
    liveFeedEl.scrollTop = liveFeedEl.scrollHeight;
  }

  function scheduleLiveRender() {
    if (!live || live.renderTimer) { return; }
    live.renderTimer = setTimeout(function () {
      live.renderTimer = null;
      renderLiveAgents();
      renderLiveReviews();
      renderLive();
    }, 150);
  }

  function applyLiveEvent(ev) {
    if (!ev || !ev.ev) { return; }
    var L = ensureLive();
    if (ev.ev === "web_meta") {
      if (ev.run_id) { L.runId = ev.run_id; }
      if (typeof ev.paused === "boolean") { L.paused = ev.paused; }
      if (typeof ev.running === "boolean") { L.running = ev.running; }
      renderLive();
      return;
    }
    if (ev.ev === "web_done") {
      L.running = false;
      L.finishing = false;
      L.paused = false;
      if (typeof ev.exit_code === "number") { L.lastCode = ev.exit_code; }
      if (ev.run_id) { L.runId = ev.run_id; }
      // The transient "Stopping…" / "Finishing…" note has served its
      // purpose; the state pill carries the outcome now.
      liveStatusEl.textContent = "";
      renderLive();
      renderLiveAgents();
      return;
    }
    if (!L.startedAt && ev.ts) {
      var parsed = Date.parse(ev.ts);
      if (!isNaN(parsed)) { L.startedAt = parsed; }
    }
    switch (ev.ev) {
      case "run_start":
        L.running = true;
        if (ev.agents) {
          for (var a = 0; a < ev.agents.length; a++) {
            liveLane({ agent: String(ev.agents[a]), dir: ev.dir || "" });
          }
        }
        break;
      case "review_start": {
        var ls = liveLane(ev);
        ls.review = ev.review || "";
        ls.attempt = ev.attempt || 1;
        ls.start = Date.now();
        ls.liveTokens = 0;
        ls.rate = 0;
        ls.lastTokens = 0;
        ls.lastAt = 0;
        liveMarkReview(ev.review, "running", ev.agent);
        break;
      }
      case "usage": {
        var lu = liveLane(ev);
        lu.liveTokens = ev.tokens || 0;
        var t = ev.ts ? Date.parse(ev.ts) : 0;
        if (t && lu.lastAt && t - lu.lastAt >= 500) {
          lu.rate = Math.round((lu.liveTokens - lu.lastTokens) / ((t - lu.lastAt) / 1000));
        }
        if (t) { lu.lastTokens = lu.liveTokens; lu.lastAt = t; }
        break;
      }
      case "review_end": {
        var lr = liveLane(ev);
        lr.review = "";
        lr.done++;
        lr.tokens += ev.tokens || 0;
        lr.liveTokens = 0;
        lr.rate = 0;
        if (liveFailed(ev.status)) { lr.failed++; }
        var statusKey = ev.status || "";
        L.counts[statusKey] = (L.counts[statusKey] || 0) + 1;
        L.tokens += ev.tokens || 0;
        liveMarkReview(ev.review, statusKey, ev.agent);
        if (live.reviews[ev.review]) { live.reviews[ev.review].runs++; }
        break;
      }
      case "merge":
        if (ev.status === "conflict") {
          pushLiveFeed({ text: (ev.review || "") + " (" + (ev.branch || "") + ") unmerged", kind: "Result", review: ev.review || "" });
        }
        break;
      case "log":
        pushLiveFeed({ text: ev.text || "", kind: "Result", review: "runner" });
        break;
      case "output":
        pushLiveFeed({ text: ev.text || "", kind: liveKindName(ev.line_kind), review: ev.review || "", repeat: ev.repeat || 0 });
        break;
      default:
        break;
    }
    scheduleLiveRender();
  }

  function laneDisplay(lane) {
    var label = lane.agent || "agent";
    var same = 0;
    for (var i = 0; i < live.laneOrd.length; i++) {
      if (live.lanes[live.laneOrd[i]].agent === lane.agent) { same++; }
    }
    if (same > 1 && lane.dir) {
      var base = lane.dir.split("/").filter(Boolean).pop();
      if (base) { label += " @" + base; }
    }
    return label;
  }

  function renderLiveAgents() {
    if (!live) { return; }
    liveAgentsBodyEl.textContent = "";
    for (var i = 0; i < live.laneOrd.length; i++) {
      var lane = live.lanes[live.laneOrd[i]];
      var tr = document.createElement("tr");
      var cells = [
        laneDisplay(lane),
        lane.review ? lane.review + (lane.attempt > 1 ? " ↻" + lane.attempt : "") : "—",
        lane.review && lane.start ? fmtElapsed(Date.now() - lane.start) : "—",
        String(lane.done),
        String(lane.failed),
        String(lane.tokens + lane.liveTokens),
        lane.rate > 0 ? String(lane.rate) : "n/a"
      ];
      for (var c = 0; c < cells.length; c++) {
        var td = document.createElement("td");
        td.textContent = cells[c];
        tr.appendChild(td);
      }
      liveAgentsBodyEl.appendChild(tr);
    }
  }

  function renderLiveReviews() {
    if (!live) { return; }
    var order = ["ok", "fail", "timeout", "skipped", "conflict", "interrupted"];
    var parts = [];
    for (var i = 0; i < order.length; i++) {
      if (live.counts[order[i]]) { parts.push(order[i] + " " + live.counts[order[i]]); }
    }
    for (var k in live.counts) {
      if (order.indexOf(k) === -1 && live.counts[k]) { parts.push(k + " " + live.counts[k]); }
    }
    liveCountsEl.textContent = parts.length ? parts.join(" · ") + " · tokens " + live.tokens : "";
    liveReviewListEl.textContent = "";
    for (var r = 0; r < live.reviewOrd.length; r++) {
      var rev = live.reviews[live.reviewOrd[r]];
      if (rev.status === "running") { continue; }
      var li = document.createElement("li");
      li.textContent = live.reviewOrd[r] + " · " + (rev.status || "pending") + (rev.runs > 1 ? " ×" + rev.runs : "");
      liveReviewListEl.appendChild(li);
    }
  }

  function renderLiveElapsed() {
    if (!live || !live.startedAt) {
      liveElapsedEl.textContent = "";
      return;
    }
    liveElapsedEl.textContent = fmtElapsed(Date.now() - live.startedAt);
  }

  function renderLive() {
    var L = ensureLive();
    var state = "NO RUN";
    var ds = "";
    if (L.running && L.paused) { state = "PAUSED"; ds = "paused"; }
    else if (L.running && L.finishing) { state = "FINISHING"; ds = "paused"; }
    else if (L.running) { state = "RUNNING"; ds = "running"; }
    else if (L.lastCode !== null && L.startedAt) { state = "DONE (exit " + L.lastCode + ")"; ds = "done"; }
    liveStateEl.textContent = state;
    liveStateEl.setAttribute("data-state", ds);
    liveRunIdEl.textContent = L.runId ? "run " + L.runId : "";
    liveArgvEl.textContent = L.argv.length ? "gauntlet " + L.argv.join(" ") : "";
    var hasRun = L.running || L.startedAt > 0;
    liveEmptyEl.hidden = hasRun;
    liveBodyEl.hidden = !hasRun;
    livePauseBtnEl.disabled = !L.running;
    livePauseBtnEl.textContent = L.paused ? "Resume" : "Pause";
    liveFinishBtnEl.disabled = !L.running || L.finishing;
    liveStopBtnEl.disabled = !L.running;
    if (!L.stopArmed) { liveStopBtnEl.textContent = "Stop"; }
    liveBackBtnEl.hidden = L.running;
    navLiveBtnEl.textContent = L.running ? "Live ●" : "Live";
    renderLiveElapsed();
    renderBlocked();
  }

  function connectLive() {
    var L = ensureLive();
    if (L.es) { return; }
    L.es = new EventSource("/api/v1/runs/current/events");
    L.es.onmessage = function (msg) {
      try { applyLiveEvent(JSON.parse(msg.data)); } catch (e) { /* ignore malformed frames */ }
    };
    if (!L.pollTimer) { L.pollTimer = setInterval(syncLiveState, 2000); }
    if (!L.tickTimer) {
      L.tickTimer = setInterval(function () {
        if (!live) { return; }
        renderLiveElapsed();
        if (live.running) { renderLiveAgents(); }
      }, 1000);
    }
  }

  function applyLiveMeta(d) {
    var L = ensureLive();
    if (!d) { return; }
    if (typeof d.running === "boolean") { L.running = d.running; }
    if (typeof d.finishing === "boolean") { L.finishing = d.finishing; }
    if (typeof d.paused === "boolean") { L.paused = d.paused; }
    if (d.runId) { L.runId = d.runId; }
    if (d.argv && d.argv.length) { L.argv = d.argv; }
    if (d.lastCode !== null && d.lastCode !== undefined) { L.lastCode = d.lastCode; }
    renderLive();
  }

  function syncLiveState() {
    return apiGet("/api/v1/runs/current").then(function (d) {
      if (!d) { return; }
      var L = ensureLive();
      applyLiveMeta(d);
      if (d.running) {
        if (!L.startedAt) { L.startedAt = Date.now(); }
        connectLive();
      }
    }, function () { /* next poll retries */ });
  }

  function resetLiveForLaunch(argv) {
    // The stream and the timers belong to the page, not to the run state:
    // dropping the old object without releasing them leaves one open
    // EventSource and two intervals behind per launch, and the server keeps
    // an SSE subscriber for each connection. The connection itself stays up
    // between runs (web_done does not close it), so only a new launch resets.
    if (live) {
      if (live.es) { live.es.close(); }
      if (live.pollTimer) { clearInterval(live.pollTimer); }
      if (live.tickTimer) { clearInterval(live.tickTimer); }
      if (live.renderTimer) { clearTimeout(live.renderTimer); }
    }
    live = newLiveState();
    live.argv = (argv || []).slice();
    live.running = true;
    live.startedAt = Date.now();
    // A new run starts with no transient note: the previous run's
    // "Stopping…" or "Finishing…" outlived its state object otherwise.
    liveStatusEl.textContent = "";
    renderLive();
    connectLive();
  }

  function liveControl(action) {
    return apiPost("/api/v1/runs/current/" + action, {}).then(function (d) {
      applyLiveMeta(d);
      renderLiveAgents();
      renderLiveReviews();
    }, function (err) {
      liveStatusEl.textContent = err && err.message ? err.message : "Control failed.";
    });
  }

  function setLiveFeedFilter(f) {
    if (!live) { return; }
    live.feedFilter = f;
    liveFeedAllBtnEl.setAttribute("aria-pressed", f === "all" ? "true" : "false");
    liveFeedErrBtnEl.setAttribute("aria-pressed", f === "err" ? "true" : "false");
    renderLiveFeed();
  }

  function launchRun() {
    if (effectiveBlockedText() || launchBusy) { return; }
    launchBusy = true;
    renderBlocked();
    footerStatusEl.textContent = "Launching...";
    apiPost("/api/v1/runs", { state: collectState() }).then(function (data) {
      var argv = (data && data.argv) || [];
      resetLiveForLaunch(argv);
      switchSection("live");
      showResult("Run accepted", argv.length ? "gauntlet " + argv.join(" ") : "Accepted.");
      footerStatusEl.textContent = "Run accepted.";
    }, function (err) {
      showResult("Launch failed", err && err.message ? err.message : "Launch failed.");
      footerStatusEl.textContent = "Launch failed.";
    }).then(function () {
      launchBusy = false;
      renderBlocked();
    });
  }

  function dryRun() {
    if (!configLoaded) {
      footerStatusEl.textContent = "Loading configuration…";
      return;
    }
    footerStatusEl.textContent = "Running dry run...";
    dryRunBtnEl.disabled = true;
    apiPost("/api/v1/runs/dry-run", { state: collectState() }).then(function (data) {
      var output = data && data.output ? String(data.output) : "";
      var argv = (data && data.argv) || [];
      showResult("Dry run", output || ("gauntlet " + argv.join(" ")));
      footerStatusEl.textContent = "Dry run complete.";
    }, function (err) {
      showResult("Dry run failed", err && err.message ? err.message : "Dry run failed.");
      footerStatusEl.textContent = "Dry run failed.";
    }).then(function () {
      dryRunBtnEl.disabled = false;
    });
  }

  // The section is kept in the hash so the browser's own Back returns to the
  // previous section, a reload lands where the reader was, and a view can be
  // linked. An unknown hash falls back to the first section rather than
  // hiding every panel.
  function sectionFromHash() {
    var name = String(location.hash || "").replace(/^#/, "");
    var panels = document.querySelectorAll("[data-panel]");
    for (var i = 0; i < panels.length; i++) {
      if (panels[i].getAttribute("data-panel") === name) { return name; }
    }
    return "reviews";
  }

  function renderSection(name, focusHeading) {
    var buttons = document.querySelectorAll("[data-section]");
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].setAttribute("aria-pressed",
        buttons[i].getAttribute("data-section") === name ? "true" : "false");
    }
    var panels = document.querySelectorAll("[data-panel]");
    for (var j = 0; j < panels.length; j++) {
      panels[j].hidden = panels[j].getAttribute("data-panel") !== name;
    }
    // The heading of the panel just shown takes focus when the switch was the
    // reader's own action: hiding the old panel can strand focus, and a
    // screen reader otherwise has no word that the page changed. The h2s are
    // tabindex="-1" for exactly this.
    if (focusHeading) {
      var heading = document.querySelector('[data-panel="' + name + '"] h2');
      if (heading) { heading.focus(); }
    }
  }

  function switchSection(name, focusHeading) {
    renderSection(name, focusHeading);
    if (sectionFromHash() !== name) {
      location.hash = name;
    }
  }

  window.addEventListener("hashchange", function () {
    renderSection(sectionFromHash());
  });

  // Any state change refreshes the argv preview, debounced. The filter box
  // is view-local and the directory applies on Reload, so neither schedules.
  document.addEventListener("input", function (ev) {
    if (ev.target === reviewFilterEl) { applyFilter(); return; }
    if (ev.target === dirInputEl) { return; }
    scheduleArgvPreview();
  });
  document.addEventListener("change", function (ev) {
    if (ev.target === reviewFilterEl) { applyFilter(); return; }
    if (ev.target === dirInputEl) { return; }
    if (ev.target === jobsEl) {
      jobsEl.value = String(clampJobs(parseIntOr(jobsEl.value, 1)));
    }
    scheduleArgvPreview();
  });

  dirFormEl.addEventListener("submit", function (ev) {
    ev.preventDefault();
    loadConfig();
  });
  errorDismissEl.addEventListener("click", hideError);

  var navButtons = document.querySelectorAll("[data-section]");
  for (var nb = 0; nb < navButtons.length; nb++) {
    navButtons[nb].addEventListener("click", function (btn) {
      return function () { switchSection(btn.getAttribute("data-section"), true); };
    }(navButtons[nb]));
  }

  targetBranchEl.addEventListener("change", function () {
    renderBranchCommands();
    scheduleArgvPreview();
  });
  branchCopyBtnEl.addEventListener("click", function () {
    var text = branchCmdPreEl.textContent || "";
    if (!text) { return; }
    function done(ok) {
      branchCmdStatusEl.textContent = ok ? "Copied." : "Copy failed — select the commands and copy them manually.";
    }
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () { done(true); }, function () { done(fallbackCopy(text)); });
    } else {
      done(fallbackCopy(text));
    }
  });

  reviewsAllOnEl.addEventListener("click", function () { setAllReviews(true); });
  reviewsAllOffEl.addEventListener("click", function () { setAllReviews(false); });

  suggestAgentEl.addEventListener("change", function () {
    updateSuggestPreviewState();
    if (suggestAgentEl.value !== fileSignalName) {
      pendingSuggestions = [];
      suggestResultsEl.hidden = true;
      suggestApplyBtnEl.disabled = true;
      suggestStatusEl.textContent = "";
    }
  });
  suggestPreviewBtnEl.addEventListener("click", previewSuggestions);
  suggestApplyBtnEl.addEventListener("click", applySuggestions);
  promptPreviewBtnEl.addEventListener("click", loadPromptPreview);
  promptCopyBtnEl.addEventListener("click", copyPrompt);

  jobsDecEl.addEventListener("click", function () {
    jobsEl.value = String(clampJobs(parseIntOr(jobsEl.value, 1) - 1));
    scheduleArgvPreview();
  });
  jobsIncEl.addEventListener("click", function () {
    jobsEl.value = String(clampJobs(parseIntOr(jobsEl.value, 1) + 1));
    scheduleArgvPreview();
  });

  livePauseBtnEl.addEventListener("click", function () {
    if (!live || !live.running) { return; }
    liveControl(live.paused ? "resume" : "pause");
  });
  liveFinishBtnEl.addEventListener("click", function () {
    if (!live || !live.running) { return; }
    liveStatusEl.textContent = "Finishing after current reviews…";
    liveControl("finish");
  });
  liveStopBtnEl.addEventListener("click", function () {
    if (!live || !live.running) { return; }
    if (!live.stopArmed) {
      live.stopArmed = true;
      liveStopBtnEl.textContent = "Confirm stop";
      setTimeout(function () {
        if (live) { live.stopArmed = false; renderLive(); }
      }, 3000);
      return;
    }
    live.stopArmed = false;
    liveStatusEl.textContent = "Stopping…";
    renderLive();
    liveControl("stop");
  });
  liveBackBtnEl.addEventListener("click", function () { switchSection("reviews", true); });
  liveFeedAllBtnEl.addEventListener("click", function () { setLiveFeedFilter("all"); });
  liveFeedErrBtnEl.addEventListener("click", function () { setLiveFeedFilter("err"); });
  liveFeedPauseBtnEl.addEventListener("click", function () {
    if (!live) { return; }
    live.feedPaused = !live.feedPaused;
    liveFeedPauseBtnEl.textContent = live.feedPaused ? "Resume feed" : "Pause feed";
    if (!live.feedPaused) { renderLiveFeed(); }
  });

  launchBtnEl.addEventListener("click", launchRun);
  dryRunBtnEl.addEventListener("click", dryRun);
  resultCloseEl.addEventListener("click", function () {
    resultPanelEl.hidden = true;
  });

  updateSuggestPreviewState();
  renderBlocked();

  (async function init() {
    renderSection(sectionFromHash());
    await loadMeta();
    await loadConfig();
    await syncLiveState();
    connectLive();
    if (live && live.running) { switchSection("live"); }
  })();
})();
