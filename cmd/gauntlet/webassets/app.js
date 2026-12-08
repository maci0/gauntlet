(function () {
  "use strict";

  function $(id) { return document.getElementById(id); }

  var metaVersionEl = $("metaVersion");
  var protocolVersionEl = $("protocolVersion");
  var dirFormEl = $("dirForm");
  var dirInputEl = $("dirInput");
  var reloadConfigEl = $("reloadConfig");
  var configInfoEl = $("configInfo");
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
    if (!configLoaded && !text) { text = "Loading configuration…"; }
    blockedMsgEl.textContent = text;
    blockedMsgEl.hidden = !text;
    launchBtnEl.disabled = !!text || launchBusy;
  }

  function collectState() {
    var seedText = seedEl.value.trim();
    var seedValue = null;
    if (seedText !== "") {
      var parsedSeed = parseInt(seedText, 10);
      seedValue = isNaN(parsedSeed) ? null : parsedSeed;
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
      if (reviewsLoadingEl) {
        reviewsLoadingEl.textContent = "Could not load reviews. Fix the directory above and choose Reload config.";
      }
      showError("Could not load configuration: " + (err && err.message ? err.message : "request failed"));
    }).then(function () {
      reloadConfigEl.disabled = false;
      reloadConfigEl.textContent = "Reload config";
    });
  }

  function applyConfig(cfg) {
    if (cfg.dir) { dirInputEl.value = String(cfg.dir); }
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
    if (cfg.warnings && cfg.warnings.length) {
      infoParts.push(cfg.warnings.length + (cfg.warnings.length === 1 ? " config warning" : " config warnings"));
      configInfoEl.title = cfg.warnings.join("\n");
    } else {
      configInfoEl.title = "";
    }
    configInfoEl.textContent = infoParts.join(" · ");

    buildSuggestOptions(cfg);
    buildAgents(cfg);
    buildReviews(cfg);
    buildMergeInto(cfg);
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

      var nameEl = document.createElement("h3");
      nameEl.className = "group-name";
      nameEl.textContent = groupName;
      headEl.appendChild(nameEl);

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
        textEl.setAttribute("tabindex", "0");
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
      var prompt = data && data.prompt ? String(data.prompt) : "";
      promptOutputEl.textContent = prompt;
      promptOutputEl.hidden = !prompt;
      promptCopyBtnEl.disabled = !prompt;
      promptStatusEl.textContent = prompt ? "" : "No prompt returned.";
    }, function (err) {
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

  function launchRun() {
    if (effectiveBlockedText() || launchBusy) { return; }
    launchBusy = true;
    renderBlocked();
    footerStatusEl.textContent = "Launching...";
    apiPost("/api/v1/runs", { state: collectState() }).then(function (data) {
      var argv = (data && data.argv) || [];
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

  function switchSection(name) {
    var buttons = document.querySelectorAll("[data-section]");
    for (var i = 0; i < buttons.length; i++) {
      buttons[i].setAttribute("aria-pressed",
        buttons[i].getAttribute("data-section") === name ? "true" : "false");
    }
    var panels = document.querySelectorAll("[data-panel]");
    for (var j = 0; j < panels.length; j++) {
      panels[j].hidden = panels[j].getAttribute("data-panel") !== name;
    }
  }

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
      return function () { switchSection(btn.getAttribute("data-section")); };
    }(navButtons[nb]));
  }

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

  launchBtnEl.addEventListener("click", launchRun);
  dryRunBtnEl.addEventListener("click", dryRun);
  resultCloseEl.addEventListener("click", function () {
    resultPanelEl.hidden = true;
  });

  updateSuggestPreviewState();
  renderBlocked();

  (async function init() {
    await loadMeta();
    await loadConfig();
  })();
})();
