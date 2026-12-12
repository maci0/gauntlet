(function () {
  "use strict";

  function $(id) {
    return document.getElementById(id);
  }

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
  var liveReviewListEl = $("liveReviewList");
  var liveFeedEl = $("liveFeed");
  var liveFeedAllBtnEl = $("liveFeedAllBtn");
  var liveFeedErrBtnEl = $("liveFeedErrBtn");
  var liveFeedPauseBtnEl = $("liveFeedPauseBtn");
  var reviewsEmptyEl = $("reviewsEmpty");
  var reviewCountEl = $("reviewCount");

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

  var railReviewsEl = $("railReviews");
  var railAgentsEl = $("railAgents");
  var railOptionsEl = $("railOptions");
  var runBadgeEl = $("runBadge");
  var setChipsEl = $("setChips");
  var reviewDetailEl = $("reviewDetail");
  var detailCloseEl = $("detailClose");
  var detailLaymanEl = $("detailLayman");
  var detailIncludeEl = $("detailInclude");
  var runSummaryEl = $("runSummary");
  var argvCopyEl = $("argvCopy");
  var confirmDialogEl = $("confirmDialog");
  var confirmListEl = $("confirmList");
  var confirmWarnEl = $("confirmWarn");
  var confirmCancelEl = $("confirmCancel");
  var confirmGoEl = $("confirmGo");
  var liveTitleEl = $("liveTitle");
  var liveMeterEl = $("liveMeter");
  var meterOkEl = $("meterOk");
  var meterBadEl = $("meterBad");
  var statDoneEl = $("statDone");
  var statFailEl = $("statFail");
  var statRunEl = $("statRun");
  var statTokEl = $("statTok");
  var liveTabsEl = $("liveTabs");
  var liveWaitingEl = $("liveWaiting");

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
  var agentRowsState = [];
  var selectedEntry = null;
  var pendingSuggestions = [];
  var pendingSuggestionChecks = [];
  var hasLoadedReviews = false;

  function parseIntOr(value, fallback) {
    var n = parseInt(String(value), 10);
    return isNaN(n) ? fallback : n;
  }

  function splitTrimmed(value, sep) {
    var out = [];
    var parts = String(value == null ? "" : value).split(sep);
    for (var i = 0; i < parts.length; i++) {
      var s = parts[i].trim();
      if (s) {
        out.push(s);
      }
    }
    return out;
  }

  function parseCommaList(value) {
    return splitTrimmed(value, ",");
  }
  function parseList(value) {
    return splitTrimmed(value, /[\s,]+/);
  }
  function parseLines(value) {
    return splitTrimmed(value, /\r?\n/);
  }

  // Best-effort Unicode fold for the review filter: strip combining marks
  // after NFD decomposition, then case-fold. Covers accented Latin names;
  // scripts without decomposition still match byte-for-byte after folding.
  function fold(value) {
    var s = String(value == null ? "" : value);
    try {
      s = s.normalize("NFD").replace(/[\u0300-\u036f]/g, "");
    } catch (e) {
      /* normalize unavailable: filter on the raw string */
    }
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
      return res.json().then(
        function (body) {
          if (!body || typeof body.code !== "number") {
            if (!res.ok) {
              throw new Error("Request failed (" + res.status + ")");
            }
            return body;
          }
          if (body.code !== 0) {
            var err = new Error(body.msg || "Request failed (" + res.status + ")");
            err.code = body.code;
            err.status = res.status;
            err.data = body.data;
            throw err;
          }
          return body.data;
        },
        function () {
          throw new Error("Request failed (" + res.status + ")");
        },
      );
    });
  }

  function apiGet(path) {
    return apiFetch(path, { method: "GET" });
  }

  function apiPost(path, payload) {
    return apiFetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
  }

  function clampJobs(n) {
    var v = isNaN(n) ? 1 : n;
    if (v < 1) {
      v = 1;
    }
    if (currentCpus > 0 && v > currentCpus) {
      v = currentCpus;
    }
    return v;
  }

  function clientBlockedText() {
    if (live && live.running) {
      return "A run is already in progress: open Run to watch, pause, or stop it.";
    }
    if (targetBranchEl.value) {
      return (
        "Target branch " +
        targetBranchEl.value +
        " is not checked out here — run the commands in Options → Target branch, or switch back to the current checkout to launch in the browser."
      );
    }
    var jobs = parseIntOr(jobsEl.value, 1);
    if (currentDirty && jobs > 1 && !stackedEl.checked) {
      return (
        "Working tree is dirty and jobs is " +
        jobs +
        ": parallel runs need a clean tree. " +
        "Set jobs to 1, commit or stash your changes, or turn on stacked pull requests."
      );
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
    // role="alert": a rewrite with the same text is announced again, and
    // this runs on every live event.
    setText(blockedMsgEl, text);
    blockedMsgEl.hidden = !text;
    launchBtnEl.disabled = !!text || launchBusy;
    renderSummary();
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
          effort: row.effortEl.value.trim(),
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
      stream: streamEl.checked,
    };
  }

  // The header line under the repository field. The tree state in it is
  // re-read with every command preview, so it cannot disagree with a
  // refusal that is about the tree.
  var infoBranch = "";
  var infoWarnings = 0;
  function renderConfigInfo() {
    var parts = [];
    if (infoBranch) {
      parts.push("branch " + infoBranch);
    }
    parts.push(currentDirty ? "uncommitted changes in the working tree" : "working tree clean");
    if (currentCpus > 0) {
      parts.push(currentCpus + " CPUs");
    }
    if (infoWarnings) {
      parts.push(infoWarnings + (infoWarnings === 1 ? " config warning" : " config warnings"));
    }
    setText(configInfoEl, parts.join(", "));
  }

  function scheduleArgvPreview() {
    renderBlocked();
    if (previewTimer) {
      clearTimeout(previewTimer);
    }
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
    apiPost("/api/v1/runs/argv", { state: state }).then(
      function (data) {
        if (seq !== previewSeq) {
          return;
        }
        var argv = (data && data.argv) || [];
        lastPreviewArgv = argv;
        renderBranchCommands();
        argvPreviewEl.textContent = "gauntlet " + argv.join(" ");
        serverBlocked = (data && data.blocked) || "";
        // The answer is about the directory in the field; the header is about
        // the one last loaded. Only when they are the same does it apply.
        if (data && typeof data.dirty === "boolean" && state.dir === currentConfigDir) {
          currentDirty = data.dirty;
          renderConfigInfo();
        }
        renderBlocked();
      },
      function (err) {
        if (seq !== previewSeq) {
          return;
        }
        argvPreviewEl.textContent = "gauntlet ";
        serverBlocked = err && err.message ? err.message : "Command preview failed.";
        renderBlocked();
      },
    );
  }

  function loadMeta() {
    return apiGet("/api/v1/meta").then(
      function (data) {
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
      },
      function (err) {
        metaVersionEl.textContent = "n/a";
        showError(
          "Could not load server info: " + (err && err.message ? err.message : "request failed"),
        );
      },
    );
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
    return apiGet("/api/v1/config" + qs)
      .then(
        function (data) {
          applyConfig(data || {});
          hideError();
        },
        function (err) {
          configFailed = true;
          if (reviewsLoadingEl) {
            reviewsLoadingEl.textContent =
              "Could not load reviews. Fix the directory above and choose Reload config.";
          }
          showError(
            "Could not load configuration: " +
              (err && err.message ? err.message : "request failed"),
          );
        },
      )
      .then(function () {
        reloadConfigEl.disabled = false;
        reloadConfigEl.textContent = "Reload config";
        renderBlocked();
      });
  }

  function shellQuote(s) {
    s = String(s);
    if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(s)) {
      return s;
    }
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
      if (argv[i] === "-C") {
        argv[i + 1] = wt;
        replaced = true;
        break;
      }
    }
    if (!replaced) {
      argv = ["-C", wt].concat(argv);
    }
    branchCmdPreEl.textContent =
      "git -C " +
      shellQuote(dir) +
      " worktree add " +
      shellQuote(wt) +
      " " +
      shellQuote(branch) +
      "\n" +
      "gauntlet " +
      argv.map(shellQuote).join(" ");
    branchCmdsEl.hidden = false;
    branchCmdStatusEl.textContent = "";
  }

  function buildTargetBranches(cfg) {
    var preserved = targetBranchEl.value;
    currentBranch = cfg.branch ? String(cfg.branch) : "";
    targetBranchEl.textContent = "";
    var cur = document.createElement("option");
    cur.value = "";
    cur.textContent = currentBranch
      ? "Current checkout (" + currentBranch + ")"
      : "Current checkout (detached HEAD)";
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
    if (!restored) {
      targetBranchEl.value = "";
    }
    renderBranchCommands();
  }

  function applyConfig(cfg) {
    // Previewed suggestions describe the repository they were read from:
    // Apply must not carry them over to another one.
    if (cfg.dir && String(cfg.dir) !== currentConfigDir) {
      pendingSuggestions = [];
      pendingSuggestionChecks = [];
      suggestListEl.textContent = "";
      suggestResultsEl.hidden = true;
      suggestApplyBtnEl.disabled = true;
      suggestStatusEl.textContent = "";
    }
    if (cfg.dir) {
      dirInputEl.value = String(cfg.dir);
      currentConfigDir = String(cfg.dir);
    }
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
    infoBranch = cfg.branch ? String(cfg.branch) : "";
    var warnings = (cfg.warnings || []).map(String);
    infoWarnings = warnings.length;
    renderConfigInfo();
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
    if (reviewsLoadingEl) {
      reviewsLoadingEl.hidden = true;
    }
    scheduleArgvPreview();
  }

  function buildSuggestOptions(cfg) {
    var preserved = suggestAgentEl.value;
    var agents = cfg.agents || [];
    suggestAgentEl.textContent = "";
    function addOption(value, label) {
      for (var i = 0; i < suggestAgentEl.options.length; i++) {
        if (suggestAgentEl.options[i].value === value) {
          return;
        }
      }
      var opt = document.createElement("option");
      opt.value = value;
      opt.textContent = label;
      suggestAgentEl.appendChild(opt);
    }
    addOption("", "Default");
    fileSignalName =
      cfg.suggest && cfg.suggest.fileSignalName ? String(cfg.suggest.fileSignalName) : "gauntlet";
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
      if (labelText) {
        addOption(valueText, labelText);
      }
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
    if (!restored) {
      suggestAgentEl.value = "";
    }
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

  // Agent marks and motion. Colour and movement show where an agent is
  // working and the rest of the page stays still. All of it is the browser's
  // own animation API: nothing is loaded for it, and prefers-reduced-motion
  // turns it off.
  var GLOW = {
    agy: "#7fb0ff",
    claude: "#f0a184",
    codex: "#a3b1ff",
    gemini: "#a99bff",
    kimi: "#6fb2ff",
  };
  var SVG_NS = "http://www.w3.org/2000/svg";
  var markSeq = 0;
  var reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");

  function motionOK() {
    return !reducedMotion.matches && typeof Element.prototype.animate === "function";
  }

  function svgEl(name, attrs) {
    var el = document.createElementNS(SVG_NS, name);
    for (var k in attrs) {
      el.setAttribute(k, attrs[k]);
    }
    return el;
  }

  // The mark for one agent: its vendor logo from logos.js, or two
  // overlapping shapes for a tool that has none. An agent label can carry a
  // model and effort (tool:model@effort); the tool picks the logo. Gradient
  // and mask ids are renamed per copy so two copies of a logo never share one.
  function agentMark(label) {
    var tool = String(label || "")
      .split(":")[0]
      .split("@")[0];
    var wrap = document.createElement("span");
    wrap.className = "agent-ic";
    var glow = document.createElement("span");
    glow.className = "glow";
    glow.style.background =
      "radial-gradient(circle, " + (GLOW[tool] || "#9fb3c4") + " 0%, transparent 68%)";
    wrap.appendChild(glow);
    var logos = window.LOGO_SVG || {};
    var svg = null;
    if (Object.prototype.hasOwnProperty.call(logos, tool)) {
      var text = String(logos[tool])
        .split("lobe-icons-")
        .join("m" + ++markSeq + "-");
      var root = new DOMParser().parseFromString(text, "image/svg+xml").documentElement;
      if (root && root.nodeName === "svg") {
        svg = document.importNode(root, true);
      }
    }
    if (!svg) {
      svg = svgEl("svg", { viewBox: "0 0 24 24" });
      svg.appendChild(svgEl("circle", { cx: "9.5", cy: "10", r: "6.5", class: "f1" }));
      svg.appendChild(
        svgEl("rect", { x: "9", y: "9", width: "11", height: "11", rx: "2.5", class: "f2" }),
      );
    }
    svg.setAttribute("aria-hidden", "true");
    wrap.appendChild(svg);
    return { el: wrap, glow: glow, svg: svg };
  }

  function wake(ui) {
    if (!motionOK() || ui.anims) {
      return;
    }
    var opts = {
      duration: 900 + Math.random() * 500,
      iterations: Infinity,
      direction: "alternate",
      easing: "ease-in-out",
    };
    ui.anims = [
      ui.mark.glow.animate(
        [
          { opacity: 0.25, transform: "scale(0.9)" },
          { opacity: 0.9, transform: "scale(1.5)" },
        ],
        opts,
      ),
      ui.mark.svg.animate(
        [
          { transform: "translateY(1.5px) rotate(-7deg) scale(0.96)" },
          { transform: "translateY(-1.5px) rotate(7deg) scale(1.12)" },
        ],
        opts,
      ),
    ];
  }

  function rest(ui) {
    if (!ui.anims) {
      return;
    }
    for (var i = 0; i < ui.anims.length; i++) {
      ui.anims[i].cancel();
    }
    ui.anims = null;
  }

  // One review ended on this lane: a pop for a pass, a shake for a failure.
  function flash(ui, bad) {
    if (!motionOK()) {
      return;
    }
    ui.mark.svg.animate(
      bad
        ? [
            { transform: "translateX(-4px)" },
            { transform: "translateX(4px)" },
            { transform: "translateX(-3px)" },
            { transform: "translateX(2px)" },
            { transform: "translateX(0)" },
          ]
        : [{ transform: "scale(1.3)" }, { transform: "scale(1)" }],
      { duration: bad ? 450 : 350, easing: bad ? "ease-out" : "cubic-bezier(0.34, 1.56, 0.64, 1)" },
    );
  }

  // A number rolls to its new value instead of jumping. It always lands on
  // the reported value, and with reduced motion it is set at once.
  var counters = new Map();
  function countTo(el, target, fmt) {
    var c = counters.get(el);
    if (!c) {
      c = { shown: 0, target: null, from: 0, t0: 0, raf: 0 };
      counters.set(el, c);
    }
    if (c.target === target) {
      return;
    }
    c.target = target;
    c.from = c.shown;
    c.t0 = performance.now();
    if (!motionOK()) {
      c.shown = target;
      el.textContent = fmt(target);
      return;
    }
    function step(now) {
      var k = Math.min(1, (now - c.t0) / 700);
      c.shown = c.from + (c.target - c.from) * (1 - Math.pow(1 - k, 3));
      el.textContent = fmt(Math.round(c.shown));
      c.raf = k < 1 ? requestAnimationFrame(step) : 0;
    }
    if (!c.raf) {
      c.raf = requestAnimationFrame(step);
    }
  }

  // The progress bar is a damped spring toward the reported share. A target
  // that moves while the bar is still travelling keeps its velocity, so the
  // bar speeds up rather than restarting.
  var SPRING = 90;
  var DAMPING = 11;
  var meter = {
    parts: [
      { el: meterOkEl, x: 0, v: 0, t: 0 },
      { el: meterBadEl, x: 0, v: 0, t: 0 },
    ],
    raf: 0,
    last: 0,
  };

  function stepMeter(now) {
    var dt = meter.last ? Math.min(now - meter.last, 50) / 1000 : 0.016;
    meter.last = now;
    var moving = false;
    for (var i = 0; i < meter.parts.length; i++) {
      var m = meter.parts[i];
      m.v += (SPRING * (m.t - m.x) - DAMPING * m.v) * dt;
      m.x += m.v * dt;
      if (Math.abs(m.t - m.x) < 0.02 && Math.abs(m.v) < 0.02) {
        m.x = m.t;
        m.v = 0;
      } else {
        moving = true;
      }
      m.el.style.width = Math.max(0, m.x) + "%";
    }
    meter.raf = moving ? requestAnimationFrame(stepMeter) : 0;
    if (!moving) {
      meter.last = 0;
    }
  }

  function setMeter(ok, bad, snap) {
    meter.parts[0].t = ok;
    meter.parts[1].t = bad;
    if (snap || !motionOK()) {
      for (var i = 0; i < meter.parts.length; i++) {
        var m = meter.parts[i];
        m.x = m.t;
        m.v = 0;
        m.el.style.width = m.x + "%";
      }
      return;
    }
    if (!meter.raf) {
      meter.raf = requestAnimationFrame(stepMeter);
    }
  }

  function renderRail() {
    var included = 0;
    for (var i = 0; i < agentRowsState.length; i++) {
      var row = agentRowsState[i];
      row.trEl.classList.toggle("off", !row.includeEl.checked);
      if (row.includeEl.checked) {
        included++;
      }
    }
    railAgentsEl.textContent = agentRowsState.length ? included + "/" + agentRowsState.length : "";
    var off = (noSandboxEl.checked ? 1 : 0) + (yoloEl.checked ? 1 : 0) + (yesEl.checked ? 1 : 0);
    railOptionsEl.textContent = off ? off + " off" : "";
    railOptionsEl.classList.toggle("warn", off > 0);
    railOptionsEl.title = off
      ? off + (off === 1 ? " safeguard is off" : " safeguards are off")
      : "";
  }

  function agentInput(kind, tool, value) {
    var el = document.createElement("input");
    el.type = "text";
    el.autocomplete = "off";
    el.spellcheck = false;
    el.placeholder = "Default";
    el.setAttribute("aria-label", kind + " for agent " + tool);
    el.value = value;
    return el;
  }

  function buildAgents(cfg) {
    var previous = {};
    for (var i = 0; i < agentRowsState.length; i++) {
      var prev = agentRowsState[i];
      previous[prev.tool] = {
        include: prev.includeEl.checked,
        model: prev.modelEl.value,
        effort: prev.effortEl.value,
      };
    }
    agentRowsState = [];
    agentRowsEl.textContent = "";
    var agents = cfg.agents || [];
    for (var idx = 0; idx < agents.length; idx++) {
      var agent = agents[idx];
      var tool = agent.tool ? String(agent.tool) : "";
      var label = agent.label ? String(agent.label) : "";
      var shown = tool || label || "n/a";
      var prior = previous[tool] || null;

      var tr = document.createElement("tr");
      var includeTd = document.createElement("td");
      var includeEl = document.createElement("input");
      includeEl.type = "checkbox";
      includeEl.checked = prior ? prior.include : true;
      includeEl.setAttribute("aria-label", "Include agent " + shown);
      includeTd.appendChild(includeEl);
      tr.appendChild(includeTd);

      var nameTd = document.createElement("td");
      nameTd.appendChild(agentMark(tool).el);
      var nameEl = document.createElement("span");
      nameEl.className = "a-name";
      nameEl.textContent = shown;
      nameTd.appendChild(nameEl);
      if (label && label !== tool) {
        var labelEl = document.createElement("span");
        labelEl.className = "a-label";
        labelEl.textContent = label;
        nameTd.appendChild(labelEl);
      }
      if (agent.custom) {
        var tagEl = document.createElement("span");
        tagEl.className = "tag";
        tagEl.textContent = "custom";
        nameTd.appendChild(tagEl);
      }
      var hasTemplate = !!(agent.argvTemplate && agent.argvTemplate.length);
      if (hasTemplate || agent.custom) {
        var templateEl = document.createElement("code");
        templateEl.className = "a-template";
        templateEl.textContent =
          "Argv template: " + (hasTemplate ? agent.argvTemplate.join(" ") : "n/a");
        nameTd.appendChild(templateEl);
      }
      tr.appendChild(nameTd);

      var modelEl = agentInput("Model", shown, prior ? prior.model : "");
      var modelTd = document.createElement("td");
      modelTd.appendChild(modelEl);
      tr.appendChild(modelTd);
      var effortEl = agentInput("Effort", shown, prior ? prior.effort : "");
      var effortTd = document.createElement("td");
      effortTd.appendChild(effortEl);
      tr.appendChild(effortTd);

      agentRowsEl.appendChild(tr);
      agentRowsState.push({
        tool: tool,
        trEl: tr,
        includeEl: includeEl,
        modelEl: modelEl,
        effortEl: effortEl,
      });
    }
    agentsEmptyEl.hidden = agents.length > 0;
    renderRail();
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
    if (!restored) {
      mergeIntoEl.value = "";
    }
  }

  // Semantic match: a curated phrase containing the whole query wins
  // outright; otherwise every query token must appear somewhere in the
  // review's folded haystack (name, summary, goal, sets, keywords,
  // phrases, layman line). Token order and extra words do not matter.
  function semanticMatch(entry, tokens, joined) {
    if (entry.phraseFolds) {
      for (var i = 0; i < entry.phraseFolds.length; i++) {
        if (entry.phraseFolds[i].indexOf(joined) !== -1) {
          return true;
        }
      }
    }
    for (var t = 0; t < tokens.length; t++) {
      if (entry.searchFold.indexOf(tokens[t]) === -1) {
        return false;
      }
    }
    return true;
  }

  // The list is flat: one row per review, however many sets name it. A set
  // chip narrows the list to that set, the search narrows it further, and
  // "Select all shown" / "Clear all shown" act on what is left.
  var activeSet = "";
  var setChipButtons = [];

  function selectedReviewCount() {
    var on = 0;
    for (var i = 0; i < reviewEntries.length; i++) {
      if (reviewEntries[i].toggleEl.checked) {
        on++;
      }
    }
    return on;
  }

  function refreshReviews() {
    var on = selectedReviewCount();
    var total = reviewEntries.length;
    var shown = 0;
    for (var i = 0; i < total; i++) {
      if (!reviewEntries[i].rowEl.hidden) {
        shown++;
      }
    }
    setText(
      reviewCountEl,
      !total
        ? ""
        : (shown === total ? "" : "Showing " + shown + " of " + total + ". ") +
            on +
            " of " +
            total +
            " selected.",
    );
    railReviewsEl.textContent = total ? on + "/" + total : "";
    if (selectedEntry) {
      detailIncludeEl.checked = selectedEntry.toggleEl.checked;
    }
    renderSummary();
  }

  function applyFilter() {
    var rawQuery = fold(reviewFilterEl.value.trim());
    var tokens = rawQuery ? rawQuery.split(/\s+/).filter(Boolean) : [];
    var anyVisible = false;
    for (var r = 0; r < reviewEntries.length; r++) {
      var entry = reviewEntries[r];
      var show =
        (!activeSet || entry.groups.indexOf(activeSet) !== -1) &&
        (tokens.length === 0 || semanticMatch(entry, tokens, rawQuery));
      entry.rowEl.hidden = !show;
      if (show) {
        anyVisible = true;
      }
    }
    reviewsEmptyEl.hidden = !(reviewEntries.length > 0 && !anyVisible);
    for (var c = 0; c < setChipButtons.length; c++) {
      setChipButtons[c].el.setAttribute(
        "aria-pressed",
        setChipButtons[c].name === activeSet ? "true" : "false",
      );
    }
    refreshReviews();
  }

  // Applies to the rows the set chip and the search left visible.
  function setAllReviews(on) {
    for (var i = 0; i < reviewEntries.length; i++) {
      if (!reviewEntries[i].rowEl.hidden) {
        reviewEntries[i].toggleEl.checked = on;
      }
    }
    refreshReviews();
    scheduleArgvPreview();
  }

  // The detail column belongs to the Reviews section: it closes with the
  // section and comes back with it.
  function syncDetail() {
    var open = !!selectedEntry && currentSection === "reviews";
    reviewDetailEl.hidden = !open;
    document.body.classList.toggle("has-detail", open);
  }

  function clearSelection() {
    selectedEntry = null;
    for (var i = 0; i < reviewEntries.length; i++) {
      reviewEntries[i].rowEl.classList.remove("selected");
    }
    syncDetail();
  }

  function selectReview(entry) {
    selectedEntry = entry;
    for (var i = 0; i < reviewEntries.length; i++) {
      reviewEntries[i].rowEl.classList.toggle("selected", reviewEntries[i] === entry);
    }
    var review = entry.review || {};
    detailNameEl.textContent = review.name ? String(review.name) : "n/a";
    detailLaymanEl.textContent = review.layman ? String(review.layman) : "";
    detailLaymanEl.hidden = !review.layman;
    detailSummaryEl.textContent = review.summary ? String(review.summary) : "n/a";
    detailDescEl.textContent = review.desc ? String(review.desc) : "n/a";
    detailOriginEl.textContent = review.origin ? String(review.origin) : "n/a";
    detailSetsEl.textContent = entry.groups.length ? entry.groups.join(", ") : "n/a";
    detailIncludeEl.checked = entry.toggleEl.checked;
    promptOutputEl.textContent = "";
    promptOutputEl.hidden = true;
    promptCopyBtnEl.disabled = true;
    promptStatusEl.textContent = "";
    syncDetail();
  }

  function setChip(name, label, count) {
    var btn = document.createElement("button");
    btn.type = "button";
    btn.textContent = label;
    var n = document.createElement("span");
    n.className = "n";
    n.textContent = String(count);
    btn.appendChild(n);
    btn.addEventListener("click", function () {
      activeSet = activeSet === name ? "" : name;
      applyFilter();
    });
    setChipsEl.appendChild(btn);
    setChipButtons.push({ name: name, el: btn });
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
    selectedEntry = null;
    reviewGroupsEl.textContent = "";
    setChipsEl.textContent = "";
    setChipButtons = [];

    // A review appears once per set in the config; fold those into one entry
    // that remembers every set naming it.
    var byName = {};
    var groups = cfg.reviewGroups || [];
    var groupCounts = [];
    for (var gi = 0; gi < groups.length; gi++) {
      var groupName = groups[gi].name ? String(groups[gi].name) : "n/a";
      var reviews = groups[gi].reviews || [];
      groupCounts.push({ name: groupName, count: reviews.length });
      for (var ri = 0; ri < reviews.length; ri++) {
        var name = reviews[ri].name ? String(reviews[ri].name) : "";
        if (!name) {
          continue;
        }
        if (!Object.prototype.hasOwnProperty.call(byName, name)) {
          byName[name] = { review: reviews[ri], groups: [] };
          reviewEntries.push(byName[name]);
        }
        byName[name].groups.push(groupName);
      }
    }
    reviewEntries.sort(function (a, b) {
      return String(a.review.name) < String(b.review.name) ? -1 : 1;
    });

    var groupStillThere = false;
    setChip("", "All", reviewEntries.length);
    for (var gc = 0; gc < groupCounts.length; gc++) {
      setChip(groupCounts[gc].name, groupCounts[gc].name, groupCounts[gc].count);
      if (groupCounts[gc].name === activeSet) {
        groupStillThere = true;
      }
    }
    if (!groupStillThere) {
      activeSet = "";
    }

    for (var e = 0; e < reviewEntries.length; e++) {
      var entry = reviewEntries[e];
      var review = entry.review;
      var reviewName = String(review.name);

      var rowEl = document.createElement("li");
      var toggleEl = document.createElement("input");
      toggleEl.type = "checkbox";
      toggleEl.setAttribute("aria-label", "Include review " + reviewName);
      toggleEl.checked =
        hasLoadedReviews && previousSelection.hasOwnProperty(reviewName)
          ? previousSelection[reviewName]
          : true;
      rowEl.appendChild(toggleEl);

      // The name is a real button: it is the keyboard's way into the detail.
      var nameBtn = document.createElement("button");
      nameBtn.type = "button";
      nameBtn.className = "r-name";
      nameBtn.textContent = reviewName;
      nameBtn.title = reviewName;
      rowEl.appendChild(nameBtn);

      var summaryEl = document.createElement("span");
      summaryEl.className = "r-sum";
      summaryEl.textContent = review.summary ? String(review.summary) : "n/a";
      rowEl.appendChild(summaryEl);

      var haystack = [
        entry.groups.join(" "),
        reviewName,
        review.summary ? String(review.summary) : "",
        review.desc ? String(review.desc) : "",
        (review.sets || []).join(" "),
        (review.keywords || []).join(" "),
        (review.phrases || []).join(" "),
        review.layman ? String(review.layman) : "",
      ].join(" ");
      entry.toggleEl = toggleEl;
      entry.rowEl = rowEl;
      entry.nameEl = nameBtn;
      entry.searchFold = fold(haystack);
      entry.phraseFolds = (review.phrases || []).map(function (ph) {
        return fold(String(ph));
      });

      rowEl.addEventListener(
        "click",
        (function (en) {
          return function (ev) {
            if (ev.target === en.toggleEl) {
              return;
            }
            selectReview(en);
            // The detail sits after the whole list in tab order; the name
            // button takes the reader there, and Close brings them back.
            if (ev.target === en.nameEl) {
              detailNameEl.focus();
            }
          };
        })(entry),
      );

      reviewGroupsEl.appendChild(rowEl);
    }

    hasLoadedReviews = true;
    if (rememberedName && Object.prototype.hasOwnProperty.call(byName, rememberedName)) {
      selectReview(byName[rememberedName]);
    } else {
      clearSelection();
    }
    applyFilter();
  }

  // What Start run will do, in one sentence, next to the exact command.
  // Anything that removes a safeguard is said in the warning colour.
  function summaryParts() {
    var on = selectedReviewCount();
    var total = reviewEntries.length;
    var included = 0;
    for (var i = 0; i < agentRowsState.length; i++) {
      if (agentRowsState[i].includeEl.checked) {
        included++;
      }
    }
    var jobs = clampJobs(parseIntOr(jobsEl.value, 1));
    var loops = parseIntOr(maxLoopsEl.value, 0);
    return {
      count: on || total,
      reviews:
        on === 0
          ? "No review selected, so the run uses the command's default set"
          : (suggestOnEl.checked ? "The suggester picks from " : "") +
            (on === total ? "all " + total : on + " of " + total) +
            " reviews",
      agents: included
        ? included + (included === 1 ? " agent" : " agents")
        : "auto-detected agents",
      pace:
        (jobs > 1 ? jobs + " at a time" : "one at a time") +
        (onceEl.checked
          ? ""
          : loops > 0
            ? ", " + loops + (loops === 1 ? " pass" : " passes")
            : ", repeating until stopped"),
      changes: stackedEl.checked
        ? "Each review that changes something opens a stacked pull request."
        : pushEl.checked
          ? "Changes are committed and pushed."
          : commitEl.checked
            ? "Changes are committed."
            : "Changes stay uncommitted in the working tree.",
      unsafe: [
        noSandboxEl.checked
          ? "The write sandbox is off: nothing limits where agents can write."
          : "",
        yoloEl.checked ? "Caution rules are off: agents are told to make bigger changes." : "",
      ].filter(Boolean),
      outward: [
        pushEl.checked && !stackedEl.checked
          ? "Commits are pushed to the remote as the run goes."
          : "",
        stackedEl.checked ? "Pull requests are opened as the run goes." : "",
      ].filter(Boolean),
    };
  }

  function renderSummary() {
    var s = summaryParts();
    var lead = s.reviews.charAt(0).toUpperCase() + s.reviews.slice(1);
    var text = lead + ", shared across " + s.agents + ", " + s.pace + ". " + s.changes;
    // aria-live: rebuild only when the sentence changes, or every live
    // event re-announces it.
    if (
      runSummaryEl.textContent ===
      text +
        s.unsafe
          .map(function (u) {
            return " " + u;
          })
          .join("")
    ) {
      renderRail();
      return;
    }
    runSummaryEl.textContent = text;
    for (var i = 0; i < s.unsafe.length; i++) {
      var bad = document.createElement("span");
      bad.className = "bad";
      bad.textContent = " " + s.unsafe[i];
      runSummaryEl.appendChild(bad);
    }
    renderRail();
  }

  function confirmRow(term, text) {
    var div = document.createElement("div");
    var dt = document.createElement("dt");
    dt.textContent = term;
    var dd = document.createElement("dd");
    dd.textContent = text;
    div.appendChild(dt);
    div.appendChild(dd);
    confirmListEl.appendChild(div);
  }

  // Start asks first when the run is large, removes a safeguard, or reaches
  // outside this machine. A small run that keeps every safeguard starts at
  // once, the same as before.
  function askOrLaunch() {
    if (effectiveBlockedText() || launchBusy) {
      return;
    }
    var s = summaryParts();
    var warnings = s.unsafe.concat(s.outward);
    if (s.count <= 30 && !warnings.length) {
      launchRun();
      return;
    }
    confirmListEl.textContent = "";
    confirmRow("Reviews", s.reviews.charAt(0).toUpperCase() + s.reviews.slice(1) + ".");
    confirmRow(
      "Agents",
      s.agents.charAt(0).toUpperCase() + s.agents.slice(1) + ", " + s.pace + ".",
    );
    confirmRow("Changes", s.changes);
    confirmRow("Command", argvPreviewEl.textContent || "");
    confirmWarnEl.textContent = "";
    for (var i = 0; i < warnings.length; i++) {
      var li = document.createElement("li");
      li.textContent = warnings[i];
      confirmWarnEl.appendChild(li);
    }
    confirmGoEl.textContent = s.unsafe.length ? "Start with safeguards off" : "Start run";
    confirmGoEl.classList.toggle("unsafe", s.unsafe.length > 0);
    confirmDialogEl.showModal();
  }

  function showResult(title, text) {
    resultTitleEl.textContent = title;
    resultOutputEl.textContent = text;
    if (!resultPanelEl.open) {
      resultPanelEl.showModal();
    }
  }

  function loadPromptPreview() {
    if (!selectedEntry) {
      return;
    }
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
    apiGet("/api/v1/config/prompt?" + params.toString())
      .then(
        function (data) {
          if (selectedEntry !== entry) {
            return;
          }
          var prompt = data && data.prompt ? String(data.prompt) : "";
          promptOutputEl.textContent = prompt;
          promptOutputEl.hidden = !prompt;
          promptCopyBtnEl.disabled = !prompt;
          promptStatusEl.textContent = prompt ? "" : "No prompt returned.";
        },
        function (err) {
          if (selectedEntry !== entry) {
            return;
          }
          promptOutputEl.textContent = "";
          promptOutputEl.hidden = true;
          promptCopyBtnEl.disabled = true;
          promptStatusEl.textContent =
            "Could not load prompt: " + (err && err.message ? err.message : "request failed");
        },
      )
      .then(function () {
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
    try {
      ok = document.execCommand("copy");
    } catch (e) {
      ok = false;
    }
    document.body.removeChild(ta);
    return ok;
  }

  // Calls done(ok) once the clipboard write settles.
  function copyText(text, done) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(
        function () {
          done(true);
        },
        function () {
          done(fallbackCopy(text));
        },
      );
    } else {
      done(fallbackCopy(text));
    }
  }

  function copyPrompt() {
    var text = promptOutputEl.textContent || "";
    if (!text) {
      return;
    }
    copyText(text, function (ok) {
      promptStatusEl.textContent = ok
        ? "Prompt copied."
        : "Copy failed - select the prompt text and copy it manually.";
    });
  }

  function previewSuggestions() {
    var state = collectState();
    suggestPreviewBtnEl.disabled = true;
    suggestStatusEl.textContent = "Loading suggestions...";
    apiPost("/api/v1/config/suggest-preview", {
      dir: state.dir,
      prompt_dir: state.promptDir,
      exclude: state.exclude || [],
    })
      .then(
        function (data) {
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
            weightEl.textContent =
              "weight " +
              (suggestion.weight === null || suggestion.weight === undefined
                ? "n/a"
                : String(suggestion.weight));
            li.appendChild(weightEl);
            suggestListEl.appendChild(li);
          }
          suggestResultsEl.hidden = false;
          suggestApplyBtnEl.disabled = suggestions.length === 0;
          suggestStatusEl.textContent = suggestions.length
            ? ""
            : data && data.error
              ? "No suggestions returned: " + String(data.error).slice(0, 300)
              : "No suggestions for this directory. The file-signal suggester reads project files — point the directory at a repository, then Reload config.";
        },
        function (err) {
          pendingSuggestions = [];
          suggestResultsEl.hidden = true;
          suggestApplyBtnEl.disabled = true;
          suggestStatusEl.textContent =
            "Could not preview suggestions: " +
            (err && err.message ? err.message : "request failed");
        },
      )
      .then(function () {
        updateSuggestPreviewState();
      });
  }

  function applySuggestions() {
    if (!pendingSuggestions.length) {
      return;
    }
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
    // Apply replaces the selection: the ticked suggestions become the
    // checked reviews and everything else is cleared. A suggestion the list
    // does not hold cannot be checked, and if none of them is in the list
    // the selection is left alone: clearing it would run the default set.
    var matched = 0;
    for (var m = 0; m < reviewEntries.length; m++) {
      if (wanted[reviewEntries[m].review.name]) {
        matched++;
      }
    }
    if (!matched) {
      suggestStatusEl.textContent =
        "None of the ticked suggestions is in the review list; the selection is unchanged.";
      return;
    }
    for (var j = 0; j < reviewEntries.length; j++) {
      reviewEntries[j].toggleEl.checked = !!wanted[reviewEntries[j].review.name];
    }
    refreshReviews();
    scheduleArgvPreview();
    suggestStatusEl.textContent =
      "Selected " +
      matched +
      (matched === 1 ? " suggested review" : " suggested reviews") +
      " and cleared the rest.";
  }

  // Live run panel: an SSE mirror of the TUI dashboard's event state,
  // plus pause/resume/finish/stop controls against the server's run.
  var live = null;
  var liveKindNames = [
    "Plain",
    "Tool",
    "Error",
    "Result",
    "Progress",
    "DiffAdd",
    "DiffDel",
    "DiffMeta",
    "Thinking",
  ];

  function newLiveState() {
    return {
      es: null,
      pollTimer: null,
      tickTimer: null,
      renderTimer: null,
      argv: [],
      runId: "",
      running: false,
      finishing: false,
      paused: false,
      lastCode: null,
      startedAt: 0,
      endedAt: 0,
      total: 0,
      loop: 0,
      tab: "all",
      lanes: {},
      laneOrd: [],
      reviews: {},
      reviewOrd: [],
      counts: {},
      tokens: 0,
      feed: [],
      feedPaused: false,
      feedFilter: "all",
      stopArmed: false,
    };
  }

  function ensureLive() {
    if (!live) {
      live = newLiveState();
    }
    return live;
  }

  function fmtElapsed(ms) {
    if (!ms || ms < 0) {
      ms = 0;
    }
    var s = Math.floor(ms / 1000);
    var h = Math.floor(s / 3600);
    var m = Math.floor((s % 3600) / 60);
    var sec = s % 60;
    function p(n) {
      return (n < 10 ? "0" : "") + n;
    }
    return h > 0 ? h + ":" + p(m) + ":" + p(sec) : p(m) + ":" + p(sec);
  }

  function liveLaneKey(ev) {
    return (ev.agent || "") + "|" + (ev.dir || "");
  }

  function liveLane(ev) {
    var k = liveLaneKey(ev);
    if (!live.lanes[k]) {
      live.lanes[k] = {
        agent: ev.agent || "",
        dir: ev.dir || "",
        review: "",
        attempt: 0,
        start: 0,
        done: 0,
        failed: 0,
        tokens: 0,
        liveTokens: 0,
        rate: 0,
        lastTokens: 0,
        lastAt: 0,
      };
      live.laneOrd.push(k);
    }
    return live.lanes[k];
  }

  function liveFailed(status) {
    return !!status && status !== "ok" && status !== "skipped" && status !== "interrupted";
  }

  function liveMarkReview(name, status, agent) {
    if (!name) {
      return;
    }
    if (!live.reviews[name]) {
      live.reviews[name] = { status: status, runs: 0, agent: agent || "" };
      live.reviewOrd.push(name);
    } else {
      live.reviews[name].status = status;
      if (agent) {
        live.reviews[name].agent = agent;
      }
    }
  }

  function liveKindName(k) {
    if (typeof k === "number") {
      return liveKindNames[k] || "Plain";
    }
    return k ? String(k) : "Plain";
  }

  function pushLiveFeed(line) {
    live.feed.push(line);
    if (live.feed.length > 300) {
      live.feed.splice(0, live.feed.length - 300);
    }
    scheduleFeedRender();
  }

  var feedRenderTimer = null;
  function scheduleFeedRender() {
    if (!live || live.feedPaused || feedRenderTimer) {
      return;
    }
    feedRenderTimer = setTimeout(function () {
      feedRenderTimer = null;
      renderLiveFeed();
    }, 120);
  }

  function renderLiveFeed() {
    if (!live || live.feedPaused) {
      return;
    }
    liveFeedEl.textContent = "";
    for (var i = 0; i < live.feed.length; i++) {
      var line = live.feed[i];
      if (live.worker && line.lane !== live.worker) {
        continue;
      }
      if (live.feedFilter === "err" && line.kind !== "Error" && line.kind !== "Result") {
        continue;
      }
      var li = document.createElement("li");
      li.setAttribute("data-k", line.kind);
      var who = document.createElement("span");
      who.className = "who";
      who.textContent = line.review || "";
      var txt = document.createElement("span");
      txt.className = "txt";
      // The "!" says error without relying on the colour.
      txt.textContent =
        (line.kind === "Error" ? "! " : "") +
        line.text +
        (line.repeat > 1 ? " (x" + line.repeat + ")" : "");
      li.appendChild(who);
      li.appendChild(txt);
      liveFeedEl.appendChild(li);
    }
    liveFeedEl.scrollTop = liveFeedEl.scrollHeight;
  }

  function scheduleLiveRender() {
    if (!live || live.renderTimer) {
      return;
    }
    live.renderTimer = setTimeout(function () {
      live.renderTimer = null;
      renderLiveAgents();
      renderLiveReviews();
      renderLive();
    }, 150);
  }

  function applyLiveEvent(ev) {
    if (!ev || !ev.ev) {
      return;
    }
    var L = ensureLive();
    if (ev.ev === "web_meta") {
      if (ev.run_id) {
        L.runId = ev.run_id;
      }
      if (typeof ev.paused === "boolean") {
        L.paused = ev.paused;
      }
      if (typeof ev.running === "boolean") {
        L.running = ev.running;
      }
      renderLive();
      return;
    }
    if (ev.ev === "web_done") {
      L.running = false;
      L.finishing = false;
      L.paused = false;
      if (typeof ev.exit_code === "number") {
        L.lastCode = ev.exit_code;
      }
      if (ev.run_id) {
        L.runId = ev.run_id;
      }
      // The transient "Stopping…" / "Finishing…" note has served its
      // purpose; the state pill carries the outcome now.
      liveStatusEl.textContent = "";
      // "Run started." under Start run would outlive the run otherwise.
      footerStatusEl.textContent = "";
      renderLive();
      renderLiveAgents();
      return;
    }
    if (!L.startedAt && ev.ts) {
      var parsed = Date.parse(ev.ts);
      if (!isNaN(parsed)) {
        L.startedAt = parsed;
      }
    }
    switch (ev.ev) {
      case "run_start":
        L.running = true;
        if (ev.total) {
          L.total = ev.total;
        }
        if (ev.agents) {
          for (var a = 0; a < ev.agents.length; a++) {
            liveLane({ agent: String(ev.agents[a]), dir: ev.dir || "" });
          }
        }
        break;
      case "loop_start":
        if (ev.loop) {
          L.loop = ev.loop;
        }
        if (ev.total) {
          L.total = ev.total;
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
        if (t) {
          lu.lastTokens = lu.liveTokens;
          lu.lastAt = t;
        }
        break;
      }
      case "review_end": {
        var lr = liveLane(ev);
        lr.review = "";
        lr.done++;
        lr.tokens += ev.tokens || 0;
        lr.liveTokens = 0;
        lr.rate = 0;
        if (liveFailed(ev.status)) {
          lr.failed++;
        }
        var statusKey = ev.status || "";
        L.counts[statusKey] = (L.counts[statusKey] || 0) + 1;
        L.tokens += ev.tokens || 0;
        liveMarkReview(ev.review, statusKey, ev.agent);
        if (live.reviews[ev.review]) {
          live.reviews[ev.review].runs++;
        }
        break;
      }
      case "merge":
        if (ev.status === "conflict") {
          pushLiveFeed({
            lane: ev.lane,
            text: (ev.review || "") + " (" + (ev.branch || "") + ") unmerged",
            kind: "Result",
            review: ev.review || "",
          });
        }
        break;
      case "log":
        pushLiveFeed({ lane: ev.lane, text: ev.text || "", kind: "Result", review: "runner" });
        break;
      case "output":
        pushLiveFeed({
          lane: ev.lane,
          text: ev.text || "",
          kind: liveKindName(ev.line_kind),
          review: ev.review || "",
          repeat: ev.repeat || 0,
        });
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
      if (live.lanes[live.laneOrd[i]].agent === lane.agent) {
        same++;
      }
    }
    if (same > 1 && lane.dir) {
      var base = lane.dir.split("/").filter(Boolean).pop();
      if (base) {
        label += " @" + base;
      }
    }
    return label;
  }

  function setText(el, text) {
    if (el.textContent !== text) {
      el.textContent = text;
    }
  }

  function fmtCount(n) {
    return String(n);
  }
  function fmtTokens(n) {
    return n.toLocaleString("en-US");
  }

  // A lane's row is built once and then only its text changes, so the
  // columns hold their place and the mark keeps its animation between ticks.
  function laneRow(lane) {
    if (lane.ui) {
      return lane.ui;
    }
    var tr = document.createElement("tr");
    var ui = {
      tr: tr,
      mark: agentMark(lane.agent),
      cells: [],
      anims: null,
      done: lane.done,
      failed: lane.failed,
    };
    for (var c = 0; c < 7; c++) {
      var td = document.createElement("td");
      if (c >= 2) {
        td.className = "num";
      }
      tr.appendChild(td);
      ui.cells.push(td);
    }
    ui.cells[0].appendChild(ui.mark.el);
    ui.label = document.createElement("span");
    ui.cells[0].appendChild(ui.label);
    liveAgentsBodyEl.appendChild(tr);
    if (motionOK()) {
      tr.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 350, easing: "ease-out" });
    }
    lane.ui = ui;
    return ui;
  }

  function renderLiveAgents() {
    if (!live) {
      return;
    }
    for (var i = 0; i < live.laneOrd.length; i++) {
      var lane = live.lanes[live.laneOrd[i]];
      var ui = laneRow(lane);
      var work = lane.review ? lane.review + (lane.attempt > 1 ? " ↻" + lane.attempt : "") : "—";
      setText(ui.label, laneDisplay(lane));
      setText(ui.cells[1], work);
      ui.cells[1].title = lane.review || "";
      setText(ui.cells[2], lane.review && lane.start ? fmtElapsed(Date.now() - lane.start) : "—");
      setText(ui.cells[3], String(lane.done));
      setText(ui.cells[4], String(lane.failed));
      ui.cells[4].classList.toggle("bad", lane.failed > 0);
      setText(ui.cells[5], fmtTokens(lane.tokens + lane.liveTokens));
      setText(ui.cells[6], lane.rate > 0 ? String(lane.rate) : "n/a");
      ui.tr.classList.toggle("idle", !lane.review);

      if (lane.done > ui.done) {
        flash(ui, lane.failed > ui.failed);
      }
      ui.done = lane.done;
      ui.failed = lane.failed;
      if (lane.review && live.running && !live.paused) {
        wake(ui);
      } else {
        rest(ui);
      }
    }
  }

  var STATUS_TEXT = {
    running: "Running",
    ok: "Passed",
    fail: "Failed",
    timeout: "Timed out",
    skipped: "Skipped",
    conflict: "Unmerged",
    interrupted: "Interrupted",
  };
  var LIVE_TABS = [
    ["all", "All"],
    ["running", "Running"],
    ["failed", "Failed"],
    ["ok", "Passed"],
  ];
  var liveTabButtons = {};

  function liveBucket(status) {
    if (status === "running") {
      return "running";
    }
    if (liveFailed(status)) {
      return "failed";
    }
    return status === "ok" ? "ok" : "other";
  }

  function buildLiveTabs() {
    for (var i = 0; i < LIVE_TABS.length; i++) {
      var btn = document.createElement("button");
      btn.type = "button";
      btn.textContent = LIVE_TABS[i][1];
      var n = document.createElement("span");
      n.className = "n";
      btn.appendChild(n);
      btn.addEventListener(
        "click",
        (function (key) {
          return function () {
            if (!live) {
              return;
            }
            live.tab = key;
            renderLiveReviews();
          };
        })(LIVE_TABS[i][0]),
      );
      liveTabsEl.appendChild(btn);
      liveTabButtons[LIVE_TABS[i][0]] = { el: btn, n: n };
    }
  }

  function renderLiveReviews() {
    if (!live) {
      return;
    }
    var tally = { all: 0, running: 0, failed: 0, ok: 0 };
    liveReviewListEl.textContent = "";
    for (var r = 0; r < live.reviewOrd.length; r++) {
      var name = live.reviewOrd[r];
      var rev = live.reviews[name];
      var bucket = liveBucket(rev.status);
      tally.all++;
      if (tally.hasOwnProperty(bucket)) {
        tally[bucket]++;
      }
      if (live.tab !== "all" && live.tab !== bucket) {
        continue;
      }
      var li = document.createElement("li");
      li.setAttribute("data-s", rev.status || "");
      if (bucket === "failed") {
        li.className = "bad";
      }
      var st = document.createElement("span");
      st.className = "st";
      st.textContent = STATUS_TEXT.hasOwnProperty(rev.status)
        ? STATUS_TEXT[rev.status]
        : rev.status || "n/a";
      var nm = document.createElement("span");
      nm.className = "nm";
      nm.textContent = name;
      nm.title = name;
      var by = document.createElement("span");
      by.className = "by";
      by.textContent = (rev.agent || "") + (rev.runs > 1 ? " ×" + rev.runs : "");
      li.appendChild(st);
      li.appendChild(nm);
      li.appendChild(by);
      liveReviewListEl.appendChild(li);
    }
    for (var key in liveTabButtons) {
      liveTabButtons[key].n.textContent = String(tally[key]);
      liveTabButtons[key].el.setAttribute("aria-pressed", live.tab === key ? "true" : "false");
      liveTabButtons[key].el.classList.toggle("bad", key === "failed" && tally.failed > 0);
    }
  }

  function renderLiveElapsed() {
    if (!live || !live.startedAt) {
      liveElapsedEl.textContent = "";
      return;
    }
    // The clock stops with the run; the tick keeps firing after it.
    if (!live.running && live.endedAt) {
      liveElapsedEl.textContent = fmtElapsed(live.endedAt - live.startedAt);
      return;
    }
    liveElapsedEl.textContent = fmtElapsed(Date.now() - live.startedAt);
  }

  // Finished, failed and running counts, and the denominator when the run
  // reported one. The total is per pass, so it scales with the pass number;
  // without one there is no share to show and the bar stays hidden.
  function liveTotals() {
    var t = { done: 0, failed: 0, running: 0, tokens: live.tokens, of: 0 };
    for (var k in live.counts) {
      t.done += live.counts[k];
      if (liveFailed(k)) {
        t.failed += live.counts[k];
      }
    }
    for (var i = 0; i < live.laneOrd.length; i++) {
      var lane = live.lanes[live.laneOrd[i]];
      if (lane.review) {
        t.running++;
      }
      t.tokens += lane.liveTokens;
    }
    if (live.total > 0) {
      t.of = Math.max(live.total * Math.max(live.loop, 1), t.done);
    }
    return t;
  }

  function resetLiveUi() {
    liveAgentsBodyEl.textContent = "";
    liveReviewListEl.textContent = "";
    liveFeedEl.textContent = "";
    counters.clear();
    setMeter(0, 0, true);
  }

  function renderLive() {
    var L = ensureLive();
    var t = liveTotals();
    var state = "No run";
    var ds = "";
    if (L.running && L.paused) {
      state = "Paused";
      ds = "paused";
    } else if (L.running && L.finishing) {
      state = "Finishing";
      ds = "paused";
    } else if (L.running) {
      state = "Running";
      ds = "running";
    } else if (L.lastCode !== null && L.startedAt) {
      if (!L.endedAt) {
        L.endedAt = Date.now();
      }
      if (t.failed > 0) {
        state = "Finished with failures (exit " + L.lastCode + ")";
        ds = "bad";
      } else if (L.lastCode !== 0) {
        state = "Ended early (exit " + L.lastCode + ")";
        ds = "bad";
      } else {
        state = "Finished";
        ds = "done";
      }
    }
    setText(liveStateEl, state);
    liveStateEl.setAttribute("data-state", ds);
    liveRunIdEl.textContent = L.runId ? "run " + L.runId : "";
    liveArgvEl.textContent = L.argv.length ? "gauntlet " + L.argv.join(" ") : "";
    var hasRun = L.running || L.startedAt > 0;
    liveEmptyEl.hidden = hasRun;
    liveBodyEl.hidden = !hasRun;
    // Read before the controls are disabled: a disabled button can lose focus.
    var controlFocused =
      !L.running &&
      [livePauseBtnEl, liveFinishBtnEl, liveStopBtnEl].indexOf(document.activeElement) !== -1;
    panel.hidden = !L.running || L.finishing;
    if (panel.hidden && panel.open) {
      panel.open = false;
    }
    livePauseBtnEl.disabled = !L.running || L.finishing;
    livePauseBtnEl.textContent = L.paused ? "Resume" : "Pause";
    liveFinishBtnEl.disabled = !L.running || L.finishing;
    liveStopBtnEl.disabled = !L.running;
    if (!L.stopArmed) {
      liveStopBtnEl.textContent = "Stop now";
      liveStopBtnEl.classList.remove("armed");
    }
    // The run controls leave with the run: three dead buttons beside the
    // outcome only ask to be clicked. Hiding the focused one would drop
    // keyboard focus to the page (SC 2.4.3), so it moves to the button
    // that replaces them.
    livePauseBtnEl.hidden = liveFinishBtnEl.hidden = liveStopBtnEl.hidden = !L.running;
    liveBackBtnEl.hidden = L.running;
    if (controlFocused) {
      liveBackBtnEl.focus();
    }
    runBadgeEl.hidden = !L.running;

    var progress = t.of ? t.done + " of " + t.of : String(t.done);
    liveTitleEl.textContent =
      progress + (t.done === 1 && !t.of ? " review finished" : " reviews finished");
    liveMeterEl.hidden = !t.of;
    if (t.of) {
      liveMeterEl.setAttribute("aria-valuemax", String(t.of));
      liveMeterEl.setAttribute("aria-valuenow", String(t.done));
      setMeter((100 * (t.done - t.failed)) / t.of, (100 * t.failed) / t.of);
    }
    countTo(statDoneEl, t.done, fmtCount);
    countTo(statFailEl, t.failed, fmtCount);
    statFailEl.classList.toggle("bad", t.failed > 0);
    countTo(statRunEl, t.running, fmtCount);
    countTo(statTokEl, t.tokens, fmtTokens);
    var left = t.of - t.done - t.running;
    liveWaitingEl.textContent = L.running && left > 0 ? left + " not started yet." : "";
    // The tab says how the run is going while the reader is elsewhere.
    document.title =
      (hasRun ? (L.running ? "(" + progress + ") " : "") + state + " — " : "") + "gauntlet";
    renderLiveElapsed();
    renderBlocked();
  }

  function connectLive() {
    var L = ensureLive();
    if (L.es) {
      return;
    }
    L.es = new EventSource("/api/v1/runs/current/events");
    L.es.onmessage = function (msg) {
      try {
        applyLiveEvent(JSON.parse(msg.data));
      } catch (e) {
        /* ignore malformed frames */
      }
    };
    if (!L.pollTimer) {
      L.pollTimer = setInterval(syncLiveState, 2000);
    }
    if (!L.tickTimer) {
      L.tickTimer = setInterval(function () {
        if (!live) {
          return;
        }
        renderLiveElapsed();
        if (live.running) {
          renderLiveAgents();
        }
      }, 1000);
    }
  }

  var panel = $("liveControls"),
    row = $("controlRow"),
    action = $("controlAction");
  var target = $("controlTarget"),
    value = $("controlValue"),
    apply = $("controlApply");
  var controlStatus = $("controlStatus"),
    commandBox = $("controlCommand");
  var controlPath = "/api/v1/runs/current/controls";
  var section = "Reviews",
    menuState = null,
    revision = 0,
    sending = false;

  function controlSection() {
    return section === "Reviews" && $("controlSets").checked ? "Review sets" : section;
  }

  function editAction() {
    var choice = menuState && (menuState.menu.Actions || [])[action.selectedIndex];
    apply.disabled = !choice || sending || menuState.finished;
    target.parentElement.hidden = !choice || !choice.TargetPrompt;
    value.parentElement.hidden = !choice || !choice.Prompt;
    $("targetLabel").textContent = choice ? choice.TargetPrompt : "";
    $("valueLabel").textContent = choice ? choice.Prompt : "";
    target.value = "";
    value.value = choice ? choice.Value : "";
    commandBox.hidden = true;
  }

  function refreshControls(reset) {
    if (reset) {
      menuState = null;
      controlStatus.textContent = "";
      action.replaceChildren();
      editAction();
      $("controlDetails").textContent = "";
      $("controlFeed").hidden = true;
    }
    if (!panel.open || panel.hidden || sending || currentSection !== "live") {
      return;
    }
    var request = ++revision,
      run = live;
    var query = new URLSearchParams({ section: controlSection(), row: row.value });
    apiGet(controlPath + "?" + query)
      .then(function (data) {
        if (request !== revision || live !== run || panel.hidden) {
          return;
        }
        var menu = data.menu,
          rows = menu.Rows || [],
          actions = menu.Actions || [];
        var changed =
          !menuState || data.runId !== menuState.runId || menu.Selected !== menuState.menu.Selected;
        menuState = data;
        $("controlDir").textContent = data.dir + (data.finished ? " (finished)" : "");
        if (
          changed ||
          rows.length !== row.options.length ||
          rows.some(function (item, i) {
            return item.ID !== row.options[i].value;
          })
        ) {
          row.replaceChildren();
          rows.forEach(function (item) {
            row.add(new Option(item.Summary, item.ID));
          });
          row.value = menu.Selected;
        } else {
          rows.forEach(function (item, i) {
            row.options[i].text = item.Summary;
          });
        }
        row.disabled = !rows.length;
        $("controlFeed").hidden = section !== "Workers" || !menu.Selected;
        $("controlDetails").textContent =
          (menu.Details || []).join("\n") ||
          (section === "Workers" ? "No isolated workers. Choose jobs to change concurrency." : "");
        $("controlHistory").textContent = (data.history || []).join("\n") || "No changes yet.";
        if (changed) {
          action.replaceChildren();
          actions.forEach(function (item) {
            action.add(new Option(item.Label, item.Action));
          });
          editAction();
        }
        apply.disabled = data.finished || !actions.length;
      })
      .catch(function (err) {
        if (request === revision) {
          apply.disabled = true;
          controlStatus.textContent = err.message;
        }
      });
  }

  panel.addEventListener("toggle", function () {
    refreshControls(true);
  });
  $("controlTabs")
    .querySelectorAll("button")
    .forEach(function (button) {
      button.addEventListener("click", function () {
        $("controlTabs")
          .querySelector('[aria-pressed="true"]')
          .setAttribute("aria-pressed", "false");
        button.setAttribute("aria-pressed", "true");
        section = button.textContent;
        $("controlSetsLabel").hidden = section !== "Reviews";
        row.replaceChildren();
        refreshControls(true);
      });
    });
  $("controlSets").addEventListener("change", function () {
    row.replaceChildren();
    refreshControls(true);
  });
  row.addEventListener("change", function () {
    refreshControls(true);
  });
  action.addEventListener("change", editAction);
  $("controlForm").addEventListener("submit", function (event) {
    event.preventDefault();
    if (apply.disabled || !menuState || sending) {
      return;
    }
    var state = menuState,
      choice = state.menu.Actions[action.selectedIndex];
    var cmd = {
      action: choice.Action,
      target: choice.TargetPrompt ? target.value : choice.Target,
      value: value.value,
    };
    revision++;
    sending = apply.disabled = true;
    controlStatus.textContent = "Applying…";
    commandBox.hidden = true;
    apiPost(controlPath, { runId: state.runId, dir: state.dir, command: cmd })
      .then(function (result) {
        if (menuState !== state) {
          return;
        }
        controlStatus.textContent = choice.Label + " applied.";
        if (result.command) {
          commandBox.value = result.command;
          commandBox.hidden = false;
          copyText(result.command, function (ok) {
            if (commandBox.value === result.command) {
              controlStatus.textContent = ok
                ? "Command copied."
                : "Select and copy the command below.";
            }
          });
        }
      })
      .catch(function (err) {
        if (menuState === state) {
          controlStatus.textContent = err.message;
        }
      })
      .finally(function () {
        sending = false;
        syncLiveState();
      });
  });

  $("controlFeed").addEventListener("click", function () {
    live.worker = Number(row.value);
    $("clearWorker").textContent = "Worker " + row.value + " ×";
    $("clearWorker").hidden = false;
    renderLiveFeed();
    $("clearWorker").focus();
  });
  $("clearWorker").addEventListener("click", function () {
    live.worker = 0;
    $("clearWorker").hidden = true;
    liveFeedAllBtnEl.focus();
    renderLiveFeed();
  });

  function applyLiveMeta(d) {
    var L = ensureLive();
    if (!d) {
      return;
    }
    if (typeof d.running === "boolean") {
      L.running = d.running;
    }
    if (typeof d.finishing === "boolean") {
      L.finishing = d.finishing;
    }
    if (typeof d.paused === "boolean") {
      L.paused = d.paused;
    }
    if (d.runId) {
      L.runId = d.runId;
    }
    if (d.argv && d.argv.length) {
      L.argv = d.argv;
    }
    if (d.lastCode !== null && d.lastCode !== undefined) {
      L.lastCode = d.lastCode;
    }
    renderLive();
  }

  function syncLiveState() {
    return apiGet("/api/v1/runs/current").then(
      function (d) {
        if (!d) {
          return;
        }
        var L = ensureLive();
        applyLiveMeta(d);
        refreshControls(false);
        if (d.running) {
          if (!L.startedAt) {
            L.startedAt = Date.now();
          }
          connectLive();
        }
      },
      function () {
        /* next poll retries */
      },
    );
  }

  function resetLiveForLaunch(argv) {
    // The stream and the timers belong to the page, not to the run state:
    // dropping the old object without releasing them leaves one open
    // EventSource and two intervals behind per launch, and the server keeps
    // an SSE subscriber for each connection. The connection itself stays up
    // between runs (web_done does not close it), so only a new launch resets.
    if (live) {
      if (live.es) {
        live.es.close();
      }
      if (live.pollTimer) {
        clearInterval(live.pollTimer);
      }
      if (live.tickTimer) {
        clearInterval(live.tickTimer);
      }
      if (live.renderTimer) {
        clearTimeout(live.renderTimer);
      }
    }
    resetLiveUi();
    $("clearWorker").hidden = true;
    panel.open = false;
    live = newLiveState();
    live.argv = (argv || []).slice();
    live.running = true;
    live.startedAt = Date.now();
    // A new run starts with no transient note: the previous run's
    // "Stopping…" or "Finishing…" outlived its state object otherwise.
    liveStatusEl.textContent = "";
    // The new state shows every line, live: the feed buttons say so too.
    liveFeedPauseBtnEl.textContent = "Pause feed";
    setLiveFeedFilter("all");
    renderLive();
    connectLive();
  }

  function liveControl(action) {
    return apiPost("/api/v1/runs/current/" + action, {}).then(
      function (d) {
        applyLiveMeta(d);
        refreshControls(false);
        renderLiveAgents();
        renderLiveReviews();
      },
      function (err) {
        liveStatusEl.textContent = err && err.message ? err.message : "Control failed.";
      },
    );
  }

  function setLiveFeedFilter(f) {
    if (!live) {
      return;
    }
    live.feedFilter = f;
    liveFeedAllBtnEl.setAttribute("aria-pressed", f === "all" ? "true" : "false");
    liveFeedErrBtnEl.setAttribute("aria-pressed", f === "err" ? "true" : "false");
    renderLiveFeed();
  }

  function launchRun() {
    if (effectiveBlockedText() || launchBusy) {
      return;
    }
    launchBusy = true;
    renderBlocked();
    footerStatusEl.textContent = "Starting…";
    apiPost("/api/v1/runs", { state: collectState() })
      .then(
        function (data) {
          resetLiveForLaunch((data && data.argv) || []);
          switchSection("live", true);
          footerStatusEl.textContent = "Run started.";
        },
        function (err) {
          showResult(
            "The run did not start",
            err && err.message ? err.message : "The server refused the run.",
          );
          footerStatusEl.textContent = "The run did not start.";
        },
      )
      .then(function () {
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
    apiPost("/api/v1/runs/dry-run", { state: collectState() })
      .then(
        function (data) {
          var output = data && data.output ? String(data.output) : "";
          var argv = (data && data.argv) || [];
          showResult("Dry run", output || "gauntlet " + argv.join(" "));
          footerStatusEl.textContent = "Dry run complete.";
        },
        function (err) {
          showResult("Dry run failed", err && err.message ? err.message : "Dry run failed.");
          footerStatusEl.textContent = "Dry run failed.";
        },
      )
      .then(function () {
        dryRunBtnEl.disabled = false;
      });
  }

  // The section is kept in the hash so the browser's own Back returns to the
  // previous section, a reload lands where the reader was, and a view can be
  // linked. An unknown hash falls back to the first section rather than
  // hiding every panel. "live" is the Run mode; every other section is a
  // Configure section, and Configure returns to the one last open.
  var currentSection = "reviews";
  var lastConfigSection = "reviews";

  function sectionFromHash() {
    var name = String(location.hash || "").replace(/^#/, "");
    var panels = document.querySelectorAll("[data-panel]");
    for (var i = 0; i < panels.length; i++) {
      if (panels[i].getAttribute("data-panel") === name) {
        return name;
      }
    }
    return "reviews";
  }

  function renderSection(name, focusHeading) {
    var mode = name === "live" ? "run" : "configure";
    currentSection = name;
    if (mode === "configure") {
      lastConfigSection = name;
    }
    document.body.setAttribute("data-mode", mode);
    var modeButtons = document.querySelectorAll(".modes [data-mode-btn]");
    for (var m = 0; m < modeButtons.length; m++) {
      modeButtons[m].setAttribute(
        "aria-pressed",
        modeButtons[m].getAttribute("data-mode-btn") === mode ? "true" : "false",
      );
    }
    var buttons = document.querySelectorAll("[data-section]");
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].setAttribute(
        "aria-pressed",
        buttons[i].getAttribute("data-section") === name ? "true" : "false",
      );
    }
    var panels = document.querySelectorAll("[data-panel]");
    for (var j = 0; j < panels.length; j++) {
      panels[j].hidden = panels[j].getAttribute("data-panel") !== name;
    }
    syncDetail();
    // The heading of the panel just shown takes focus when the switch was the
    // reader's own action: hiding the old panel can strand focus, and a
    // screen reader otherwise has no word that the page changed. The h2s are
    // tabindex="-1" for exactly this.
    if (focusHeading) {
      var heading = document.querySelector('[data-panel="' + name + '"] h2');
      if (heading) {
        heading.focus();
      }
    }
  }

  function switchSection(name, focusHeading) {
    renderSection(name, focusHeading);
    if (sectionFromHash() !== name) {
      location.hash = name;
    }
  }

  // Files change while the reader is in an editor or a terminal: coming
  // back to the tab re-reads the tree state and the refusal with it.
  window.addEventListener("focus", function () {
    if (configLoaded) {
      scheduleArgvPreview();
    }
  });

  window.addEventListener("hashchange", function () {
    renderSection(sectionFromHash());
  });

  // Any state change refreshes the argv preview, debounced. The filter box
  // is view-local and the directory applies on Reload, so neither schedules.
  document.addEventListener("input", function (ev) {
    if (ev.target === reviewFilterEl) {
      applyFilter();
      return;
    }
    if (ev.target === dirInputEl) {
      return;
    }
    scheduleArgvPreview();
  });
  document.addEventListener("change", function (ev) {
    if (ev.target === reviewFilterEl) {
      applyFilter();
      return;
    }
    if (ev.target === dirInputEl) {
      return;
    }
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
    navButtons[nb].addEventListener(
      "click",
      (function (btn) {
        return function () {
          switchSection(btn.getAttribute("data-section"), true);
        };
      })(navButtons[nb]),
    );
  }
  var modeButtons = document.querySelectorAll("[data-mode-btn]");
  for (var mb = 0; mb < modeButtons.length; mb++) {
    modeButtons[mb].addEventListener(
      "click",
      (function (btn) {
        return function () {
          switchSection(
            btn.getAttribute("data-mode-btn") === "run" ? "live" : lastConfigSection,
            true,
          );
        };
      })(modeButtons[mb]),
    );
  }

  // A row's own checkbox, and the copy of it in the detail column.
  reviewGroupsEl.addEventListener("change", refreshReviews);
  detailIncludeEl.addEventListener("change", function () {
    if (!selectedEntry) {
      return;
    }
    selectedEntry.toggleEl.checked = detailIncludeEl.checked;
    refreshReviews();
  });
  detailCloseEl.addEventListener("click", function () {
    var back = selectedEntry ? selectedEntry.nameEl : null;
    clearSelection();
    if (back) {
      back.focus();
    }
  });
  agentRowsEl.addEventListener("change", renderRail);

  targetBranchEl.addEventListener("change", function () {
    renderBranchCommands();
    scheduleArgvPreview();
  });
  branchCopyBtnEl.addEventListener("click", function () {
    var text = branchCmdPreEl.textContent || "";
    if (!text) {
      return;
    }
    copyText(text, function (ok) {
      branchCmdStatusEl.textContent = ok
        ? "Copied."
        : "Copy failed — select the commands and copy them manually.";
    });
  });

  reviewsAllOnEl.addEventListener("click", function () {
    setAllReviews(true);
  });
  reviewsAllOffEl.addEventListener("click", function () {
    setAllReviews(false);
  });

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
    if (!live || !live.running) {
      return;
    }
    liveControl(live.paused ? "resume" : "pause");
  });
  liveFinishBtnEl.addEventListener("click", function () {
    if (!live || !live.running) {
      return;
    }
    liveStatusEl.textContent = "Finishing after current reviews…";
    liveControl("finish");
  });
  liveStopBtnEl.addEventListener("click", function () {
    if (!live || !live.running) {
      return;
    }
    if (!live.stopArmed) {
      live.stopArmed = true;
      liveStopBtnEl.textContent = "Click again to stop";
      liveStopBtnEl.classList.add("armed");
      // The relabel alone is not reliably announced on a focused button.
      var armedNote = "Press Stop again within 3 seconds to stop the run.";
      liveStatusEl.textContent = armedNote;
      setTimeout(function () {
        if (liveStatusEl.textContent === armedNote) {
          liveStatusEl.textContent = "";
        }
        if (live) {
          live.stopArmed = false;
          renderLive();
        }
      }, 3000);
      return;
    }
    live.stopArmed = false;
    liveStatusEl.textContent = "Stopping…";
    renderLive();
    liveControl("stop");
  });
  liveBackBtnEl.addEventListener("click", function () {
    switchSection(lastConfigSection, true);
  });
  liveFeedAllBtnEl.addEventListener("click", function () {
    setLiveFeedFilter("all");
  });
  liveFeedErrBtnEl.addEventListener("click", function () {
    setLiveFeedFilter("err");
  });
  liveFeedPauseBtnEl.addEventListener("click", function () {
    if (!live) {
      return;
    }
    live.feedPaused = !live.feedPaused;
    liveFeedPauseBtnEl.textContent = live.feedPaused ? "Resume feed" : "Pause feed";
    if (!live.feedPaused) {
      renderLiveFeed();
    }
  });

  launchBtnEl.addEventListener("click", askOrLaunch);
  dryRunBtnEl.addEventListener("click", dryRun);
  resultCloseEl.addEventListener("click", function () {
    resultPanelEl.close();
  });
  confirmCancelEl.addEventListener("click", function () {
    confirmDialogEl.close();
  });
  confirmGoEl.addEventListener("click", function () {
    confirmDialogEl.close();
    launchRun();
  });
  argvCopyEl.addEventListener("click", function () {
    copyText(argvPreviewEl.textContent || "", function (ok) {
      footerStatusEl.textContent = ok
        ? "Command copied."
        : "Copy failed: select the command and copy it manually.";
    });
  });
  buildLiveTabs();

  updateSuggestPreviewState();
  renderBlocked();

  (async function init() {
    renderSection(sectionFromHash());
    await loadMeta();
    await loadConfig();
    await syncLiveState();
    connectLive();
    if (live && live.running) {
      switchSection("live");
    }
  })();
})();
