(() => {
  function $(id) {
    return document.getElementById(id);
  }

  // Disabling the focused control drops focus to the page body, stranding a
  // keyboard reader (SC 2.4.3). Busy states disable their own button on every
  // click-send path, so route those disables through here and move focus
  // somewhere named and stable: the status line that says what is happening.
  function disableKeepingFocus(el, statusEl) {
    if (document.activeElement === el && statusEl) {
      statusEl.focus();
    }
    el.disabled = true;
  }

  var metaVersionEl = $("metaVersion");
  var protocolVersionEl = $("protocolVersion");
  var dirInputEl = $("dirInput");
  var reloadConfigEl = $("reloadConfig");
  var configWarningsEl = $("configWarnings");
  var errorBannerEl = $("errorBanner");
  var errorTextEl = $("errorText");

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
  var targetBranchEl = $("targetBranch");
  var branchCmdsEl = $("branchCmds");
  var branchCmdPreEl = $("branchCmdPre");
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
  var liveRerunBtnEl = $("liveRerunBtn");
  var liveStatusEl = $("liveStatus");
  var liveAgentsBodyEl = $("liveAgentsBody");
  var liveReviewListEl = $("liveReviewList");
  var liveReviewEmptyEl = $("liveReviewEmpty");
  var liveFeedEl = $("liveFeed");
  var liveFeedEmptyEl = $("liveFeedEmpty");
  var liveFeedAllBtnEl = $("liveFeedAllBtn");
  var liveFeedErrBtnEl = $("liveFeedErrBtn");
  var liveFeedPauseBtnEl = $("liveFeedPauseBtn");
  var reviewsEmptyEl = $("reviewsEmpty");
  var reviewsEmptyTextEl = $("reviewsEmptyText");
  var reviewsClearFilterEl = $("reviewsClearFilter");

  var detailNameEl = $("detailName");
  var promptPreviewBtnEl = $("promptPreviewBtn");
  var promptCopyBtnEl = $("promptCopyBtn");
  var promptOutputEl = $("promptOutput");
  var promptStatusEl = $("promptStatus");

  var agentRowsEl = $("agentRows");

  var jobsEl = $("jobs");
  var jobsHintEl = $("jobsHintText");
  var timeoutEl = $("timeout");
  var retriesEl = $("retries");
  var maxLoopsEl = $("maxLoops");
  var onceEl = $("once");
  var commitEl = $("commit");
  var pushEl = $("push");
  var mergeIntoEl = $("mergeInto");
  var stackedEl = $("stacked");
  var promptDirEl = $("promptDir");

  var yoloEl = $("yolo");
  var yesEl = $("yes");
  var noSandboxEl = $("noSandbox");

  var keepRunsEl = $("keepRuns");
  var maxFixesEl = $("maxFixes");
  var maxFixLinesEl = $("maxFixLines");

  var argvPreviewEl = $("argvPreview");
  var argvCopyEl = $("argvCopy");
  var blockedMsgEl = $("blockedMsg");
  var launchBtnEl = $("launchBtn");
  var dryRunBtnEl = $("dryRunBtn");
  var footerStatusEl = $("footerStatus");
  var resultPanelEl = $("resultPanel");
  var resultCloseEl = $("resultClose");

  var railReviewsEl = $("railReviews");
  var railAgentsEl = $("railAgents");
  var railOptionsEl = $("railOptions");
  var runBadgeEl = $("runBadge");
  var setChipsEl = $("setChips");
  var reviewDetailEl = $("reviewDetail");
  var detailLaymanEl = $("detailLayman");
  var detailIncludeEl = $("detailInclude");
  var runSummaryEl = $("runSummary");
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
  // The directories the form was read from, which a run is started with.
  var currentConfigDir = "";
  var currentPromptDir = "";
  var lastPreviewArgv = [];
  var launchBusy = false;
  var pendingRun = null; // the run the open confirmation asks about
  var dryRunBusy = false;
  var previewTimer = null; // set while the command shown is older than the form
  var previewSeq = 0;
  var previewed = Promise.resolve(); // the newest preview, answered
  var reviewEntries = [];
  var agentRowsState = [];
  var selectedEntry = null;
  var pendingSuggestions = [];

  // One browser-locale formatter for every count the page shows: tokens
  // grouped while finished counts did not, and both under a hard-coded
  // en-US that read 1,234,567 to a reader whose digits group as 1.234.567.
  // Declared before the first render that can show a count, so rail, chip,
  // review, and live counts share it too.
  var countFormat = new Intl.NumberFormat();
  function fmtCount(n) {
    return countFormat.format(n);
  }

  // Plural category from the browser's rules, beside the count above:
  // a binary n === 1 pick calls every non-1 count one form, but Russian,
  // Polish, and Arabic split few/many (Arabic also zero/two) and Japanese
  // has only other. Choose the English singular/plural pair by the
  // reported category.
  var pluralRules = new Intl.PluralRules();
  function pluralCategory(n) {
    return pluralRules.select(n);
  }
  function mkEl(tag, className, text) {
    var el = document.createElement(tag);
    if (className) {
      el.className = className;
    }
    if (text !== undefined) {
      el.textContent = text;
    }
    return el;
  }
  function mkBtn(className, text) {
    var btn = mkEl("button", className, text);
    btn.type = "button";
    return btn;
  }
  function mkCheck(ariaLabel, checked) {
    var el = mkEl("input");
    el.type = "checkbox";
    el.checked = checked;
    el.setAttribute("aria-label", ariaLabel);
    return el;
  }
  function tdWith(child) {
    var td = document.createElement("td");
    td.appendChild(child);
    return td;
  }
  function setPressed(el, on) {
    el.setAttribute("aria-pressed", on ? "true" : "false");
  }
  // Two-digit field through the browser-locale formatter, so an elapsed
  // clock shows the reader's digits (05 in Arabic-Indic digits, grouped
  // hours in `fmtCount`) instead of ASCII padding beside them.
  var pad2Format = new Intl.NumberFormat(undefined, { minimumIntegerDigits: 2 });
  function fmtPad2(n) {
    return pad2Format.format(n);
  }

  // A role="switch" checkbox must carry aria-checked in step with its
  // checked state; the native state alone is not exposed on the switch
  // role in every browser, so a screen reader announces no on/off (4.1.2).
  function syncSwitches() {
    for (var el of document.querySelectorAll('input[role="switch"]')) {
      el.setAttribute("aria-checked", el.checked ? "true" : "false");
    }
  }

  // The integer in a number field, or fallback for an empty one. The server
  // refuses one too large for it. Not parseInt, which reads 1e3 as 1.
  function parseIntOr(value, fallback) {
    var n = value === "" ? Number.NaN : Number(value);
    return Number.isInteger(n) ? n : fallback;
  }

  function splitTrimmed(value, sep) {
    return value
      .split(sep)
      .map((part) => part.trim())
      .filter(Boolean);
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
  // The mark class is every Mn rune, as the Go SearchFold strips, not only
  // the Latin block: "a" plus U+20D0 (or a Hebrew point, a kana voicing
  // mark) decomposed and searched as "a" in the picker but not here.
  function fold(value) {
    var s = String(value)
      .normalize("NFD")
      .replace(/\p{Mn}/gu, "");
    // One fold, spelled the way the Go SearchFold spells it on the
    // dashboard and in `gauntlet pick`: final sigma searches as sigma.
    // toLowerCase maps Σ->σ but leaves ς, so "ΟΣ" found the review and
    // "ος" did not, though they are one word. The long s and the micro
    // sign fold the same way there (Go folds by SimpleFold orbit):
    // toLowerCase leaves ſ and µ standing apart from s and μ, so a
    // name spelled with either was unfindable by its ordinary spelling.
    return s.toLowerCase().replace(/ς/g, "σ").replace(/ſ/g, "s").replace(/µ/g, "μ");
  }

  function showError(message) {
    errorTextEl.textContent = message;
    errorBannerEl.hidden = false;
    // Tie the banner to the field it blames, so a screen reader lands on the
    // reason when it reaches the input (SC 3.3.1, 4.1.3). Config failures
    // are about the repository path.
    dirInputEl.setAttribute("aria-invalid", "true");
    dirInputEl.setAttribute("aria-describedby", "dirInputHint errorText");
  }

  function hideError() {
    errorTextEl.textContent = "";
    errorBannerEl.hidden = true;
    dirInputEl.removeAttribute("aria-invalid");
    dirInputEl.setAttribute("aria-describedby", "dirInputHint");
  }

  // Resolves with the data of the server's {code, msg, data} envelope, and
  // rejects with its message. The page and the server ship in one binary, so
  // data always has the fields docs/WEB.md lists.
  function apiFetch(path, options) {
    return fetch(path, options).then(
      (res) =>
        res
          .json()
          .catch(() => null)
          .then((body) => {
            if (body?.code !== 0) {
              throw new Error(body?.msg || `Request failed (${res.status})`);
            }
            return body.data;
          }),
      () => {
        throw new Error("The server does not answer. Check that gauntlet web is still running.");
      },
    );
  }

  function apiGet(path) {
    return apiFetch(path, { method: "GET" });
  }

  function apiPost(path, payload, headers) {
    return apiFetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", ...headers },
      body: JSON.stringify(payload),
    });
  }

  function clampJobs(n) {
    return Math.max(Math.min(n, currentCpus || n), 1);
  }

  // The first number the browser rejects, in its words. Such a field reads as
  // empty or 0, and 0 lifts a limit. Jobs corrects itself.
  var numberInputs = null;
  function badNumber() {
    if (!numberInputs) {
      numberInputs = [];
      for (var el of document.querySelectorAll('input[type="number"]')) {
        numberInputs.push({
          el: el,
          label: document.querySelector(`label[for="${el.getAttribute("id")}"]`),
        });
      }
    }
    for (var item of numberInputs) {
      if (item.el !== jobsEl && !item.el.validity.valid) {
        return `${item.label.textContent}: ${item.el.validationMessage}`;
      }
    }
    return "";
  }

  function clientBlockedText() {
    if (live.running) {
      return "A run is already in progress: open Run to watch, pause, or stop it.";
    }
    var bad = badNumber();
    if (bad) {
      return bad;
    }
    if (
      configLoaded &&
      (dirInputEl.value.trim() !== currentConfigDir ||
        promptDirEl.value.trim() !== currentPromptDir)
    ) {
      return "The repository or prompt directory has changed: choose Reload config to read it.";
    }
    if (targetBranchEl.value) {
      return (
        "Target branch " +
        targetBranchEl.value +
        " is not checked out here. Run the commands in Options → Target branch, or switch back to the current checkout to launch in the browser."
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

  function renderBlocked(withRail = true) {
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
    dryRunBtnEl.disabled = !!text || launchBusy || dryRunBusy || !configLoaded;
    liveRerunBtnEl.disabled = launchBusy;
    renderSummary(withRail);
  }

  function collectState() {
    var seedText = $("seed").value.trim();
    var seedValue = null;
    if (seedText !== "") {
      // --seed is a uint64 and a JS number is exact only to 2^53: parseInt
      // would round a larger seed and the run would replay a different one.
      // BigInt reads every digit, and the decimal string carries it exactly
      // (the server takes a number or a string for this field). Text BigInt
      // refuses is sent as typed, so the server's parse is what reports why.
      try {
        seedValue = BigInt(seedText).toString();
      } catch {
        seedValue = seedText;
      }
    }
    var selectedAgents = agentRowsState
      .filter((row) => row.includeEl.checked)
      .map((row) => ({
        tool: row.tool,
        model: row.modelEl.value.trim(),
        effort: row.effortEl.value.trim(),
      }));
    var selectedReviews = reviewEntries.filter((e) => e.toggleEl.checked).map((e) => e.review.name);
    return {
      dir: currentConfigDir,
      promptDir: currentPromptDir,
      selectedReviews: selectedReviews,
      suggestOn: suggestOnEl.checked,
      suggestAgent: suggestAgentEl.value,
      suggestTimeout: suggestTimeoutEl.value.trim(),
      exclude: parseList($("exclude").value),
      append: $("append").value,
      paths: parseCommaList($("paths").value),
      maxReviews: parseIntOr($("maxReviews").value, 0),
      selectedAgents: selectedAgents,
      continueSessions: $("continueSessions").checked,
      jobs: clampJobs(parseIntOr(jobsEl.value, 1)),
      jobsTarget: $("jobsTarget").value.trim(),
      timeout: timeoutEl.value.trim(),
      runtime: $("runtime").value.trim(),
      tokenBudget: parseIntOr($("tokenBudget").value, 0),
      retries: parseIntOr(retriesEl.value, null),
      once: onceEl.checked,
      maxLoops: parseIntOr(maxLoopsEl.value, 0),
      seed: seedValue,
      commit: commitEl.checked,
      push: pushEl.checked,
      mergeInto: mergeIntoEl.value,
      stacked: stackedEl.checked,
      prBase: $("prBase").value.trim(),
      pushRemote: $("pushRemote").value.trim(),
      resolveConflicts: $("resolveConflicts").checked,
      maxFixes: parseIntOr(maxFixesEl.value, null),
      maxFixLines: parseIntOr(maxFixLinesEl.value, null),
      yolo: yoloEl.checked,
      yes: yesEl.checked,
      noSandbox: noSandboxEl.checked,
      sandboxWrite: parseLines($("sandboxWrite").value),
      keepRuns: parseIntOr(keepRunsEl.value, null),
      semcode: $("semcode").checked,
      usageCmd: $("usageCmd").value.trim(),
      usageLimit: Number($("usageLimit").value),
      logFile: $("logFile").value.trim(),
      quiet: $("quiet").checked,
      raw: $("raw").checked,
      stream: $("stream").checked,
    };
  }

  // What a reload would take from the reader: the directory, every option, and
  // the ticked reviews and agents. It stays in this tab's session storage.
  function formState() {
    var fields = {};
    for (var el of optionFields()) {
      fields[el.getAttribute("id")] = el.type === "checkbox" ? el.checked : el.value;
    }
    return {
      dir: currentConfigDir,
      fields: fields,
      reviews: Object.fromEntries(reviewEntries.map((e) => [e.review.name, e.toggleEl.checked])),
      agents: Object.fromEntries(
        agentRowsState.map((row) => [
          row.tool,
          {
            include: row.includeEl.checked,
            model: row.modelEl.value,
            effort: row.effortEl.value,
          },
        ]),
      ),
    };
  }

  // The fields of index.html that shape a run. The rows built from the
  // configuration have no id.
  function optionFields() {
    return ["input", "select", "textarea"]
      .flatMap((tag) => [...document.querySelectorAll(`[data-panel] ${tag}`)])
      .filter((el) => el.getAttribute("id") && el !== reviewFilterEl && !panel.contains(el));
  }

  // Set from a reload until the configuration it needs has loaded.
  var restored = null;

  function restoreForm() {
    if (performance.getEntriesByType("navigation")[0]?.type !== "reload") {
      return;
    }
    try {
      restored = JSON.parse(sessionStorage.getItem("form"));
    } catch {
      // Storage is off, so nothing was saved.
    }
    if (!restored) {
      return;
    }
    dirInputEl.value = restored.dir;
    for (var el of optionFields()) {
      var was = restored.fields[el.getAttribute("id")];
      if (typeof was === "boolean") {
        el.checked = was;
      } else if (was !== undefined) {
        el.value = was;
      }
    }
  }

  window.addEventListener("pagehide", () => {
    try {
      sessionStorage.setItem("form", JSON.stringify(restored ?? formState()));
    } catch {
      // Storage is off or full: a reload starts from the defaults.
    }
  });

  // The header line under the repository field. The tree state in it is
  // re-read with every command preview, so it cannot disagree with a
  // refusal that is about the tree.
  var infoWarnings = 0;
  function renderConfigInfo() {
    var parts = [];
    if (currentBranch) {
      parts.push(`branch ${currentBranch}`);
    }
    parts.push(currentDirty ? "uncommitted changes in the working tree" : "working tree clean");
    if (currentCpus > 0) {
      parts.push(`${fmtCount(currentCpus)} CPUs`);
    }
    if (infoWarnings) {
      parts.push(
        fmtCount(infoWarnings) +
          (pluralCategory(infoWarnings) === "one" ? " config warning" : " config warnings"),
      );
    }
    setText($("configInfo"), parts.join(", "));
  }

  // Called for every change: a note about the form as it was goes too.
  function scheduleArgvPreview() {
    if (!launchBusy && !dryRunBusy) {
      footerStatusEl.textContent = "";
    }
    renderBlocked();
    clearTimeout(previewTimer);
    previewTimer = setTimeout(refreshArgvPreview, 300);
  }

  // Calls use once the command on screen is the form's.
  function withCurrentCommand(use) {
    if (previewTimer) {
      refreshArgvPreview();
    }
    var newest = previewed;
    newest.then(() => (newest === previewed && !previewTimer ? use() : withCurrentCommand(use)));
  }

  function noPreview(reason) {
    argvPreviewEl.textContent = argvPreviewEl.title = "n/a";
    argvCopyEl.disabled = true;
    serverBlocked = reason;
    renderBlocked();
  }

  function refreshArgvPreview() {
    clearTimeout(previewTimer);
    previewTimer = null;
    var seq = ++previewSeq;
    if (badNumber()) {
      noPreview("");
      return;
    }
    var state = collectState();
    previewed = apiPost("/api/v1/runs/argv", { state: state }).then(
      (data) => {
        if (seq !== previewSeq) {
          return;
        }
        lastPreviewArgv = data.argv;
        renderBranchCommands();
        argvPreviewEl.textContent = commandLine(data.argv);
        // The preview truncates with an ellipsis; the full command is the
        // one thing a reader copies to replay, so it stays reachable
        // whole on hover and to the copy button beside it.
        argvPreviewEl.title = argvPreviewEl.textContent;
        argvCopyEl.disabled = false;
        serverBlocked = data.blocked;
        // Another directory may have loaded since.
        if (state.dir === currentConfigDir) {
          currentDirty = data.dirty;
          renderConfigInfo();
        }
        renderBlocked();
      },
      (err) => {
        if (seq === previewSeq) {
          noPreview(err.message);
        }
      },
    );
  }

  function loadMeta() {
    return apiGet("/api/v1/meta").then(
      (data) => {
        metaVersionEl.textContent = data.version;
        protocolVersionEl.textContent = `, protocol ${data.protocol_version}`;
        protocolVersionEl.hidden = false;
        if (!dirInputEl.value.trim()) {
          dirInputEl.value = data.dir;
        }
      },
      (err) => {
        metaVersionEl.textContent = "n/a";
        showError(`Could not load server info: ${err.message}`);
      },
    );
  }

  function loadConfig() {
    var query = new URLSearchParams({
      dir: dirInputEl.value.trim(),
      prompt_dir: promptDirEl.value.trim(),
    });
    var hadFocus = document.activeElement === reloadConfigEl;
    configFailed = false;
    renderBlocked();
    disableKeepingFocus(reloadConfigEl, errorTextEl);
    reloadConfigEl.textContent = "Loading...";
    reviewsLoadingEl.hidden = false;
    reviewsLoadingEl.textContent = "Loading reviews…";
    return apiGet(`/api/v1/config?${query}`)
      .then(
        (data) => {
          applyConfig(data);
          hideError();
        },
        (err) => {
          configFailed = true;
          reviewsLoadingEl.textContent =
            "Could not load reviews. Fix the directory above and choose Reload config.";
          showError(`Could not load configuration: ${err.message}`);
        },
      )
      .then(() => {
        reloadConfigEl.disabled = false;
        reloadConfigEl.textContent = "Reload config";
        if (hadFocus && document.activeElement === document.body) {
          reloadConfigEl.focus();
        }
        renderBlocked();
      });
  }

  function shellQuote(s) {
    if (/^[A-Za-z0-9_@%+=:,./-]+$/.test(s)) {
      return s;
    }
    return `'${s.replace(/'/g, "'\\''")}'`;
  }

  // The command line for argv, as a reader can paste it into a shell.
  function commandLine(argv) {
    return ["gauntlet", ...argv].map(shellQuote).join(" ");
  }

  function branchWorktreePath(dir, branch) {
    var slug = branch.replace(/[^A-Za-z0-9._-]+/g, "-");
    return `${dir.replace(/\/+$/, "")}-web-${slug}`;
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
    var dir = currentConfigDir;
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
      commandLine(argv);
    branchCmdsEl.hidden = false;
    branchCmdStatusEl.textContent = "";
  }

  function repopulateSelect(el, pairs) {
    var preserved = restored?.fields[el.getAttribute("id")] ?? el.value;
    el.textContent = "";
    var seen = Object.create(null);
    for (var i = 0; i < pairs.length; i++) {
      var value = pairs[i][0];
      if (seen[value]) {
        continue;
      }
      seen[value] = true;
      el.appendChild(new Option(pairs[i][1], value));
    }
    el.value = preserved && seen[preserved] ? preserved : "";
  }

  function branchPairs(firstLabel, branches) {
    return [["", firstLabel], ...branches.map((b) => [b, b])];
  }

  function clearPendingSuggestions() {
    pendingSuggestions = [];
    suggestListEl.textContent = "";
    suggestResultsEl.hidden = true;
    suggestApplyBtnEl.disabled = true;
    suggestStatusEl.textContent = "";
  }

  function buildTargetBranches(cfg) {
    repopulateSelect(
      targetBranchEl,
      branchPairs(
        currentBranch ? `Current checkout (${currentBranch})` : "Current checkout (detached HEAD)",
        cfg.branches,
      ),
    );
    renderBranchCommands();
  }

  function applyConfig(cfg) {
    // Previewed suggestions describe the repository they were read from:
    // Apply must not carry them over to another one.
    if (cfg.dir !== currentConfigDir) {
      clearPendingSuggestions();
    }
    dirInputEl.value = cfg.dir;
    currentConfigDir = cfg.dir;
    currentPromptDir = promptDirEl.value = cfg.promptDir;
    timeoutEl.placeholder = cfg.defaults.timeout;
    suggestTimeoutEl.placeholder = cfg.defaults.suggestTimeout;
    retriesEl.placeholder = cfg.defaults.retries;
    keepRunsEl.placeholder = cfg.defaults.keepRuns;
    maxFixesEl.placeholder = cfg.defaults.maxFixes;
    maxFixLinesEl.placeholder = cfg.defaults.maxFixLines;
    currentCpus = cfg.cpus;
    jobsEl.max = currentCpus;
    jobsHintEl.textContent = `Maximum ${fmtCount(currentCpus)} (CPUs).`;
    jobsEl.value = clampJobs(parseIntOr(jobsEl.value, 1));
    currentDirty = cfg.dirty;
    currentBranch = cfg.branch;
    infoWarnings = cfg.warnings.length;
    renderConfigInfo();
    // The warnings are the reason a review may be missing or overridden, so
    // they are shown as text: a title tooltip is hover-only, and the CLI
    // prints the same lines to stderr.
    configWarningsEl.replaceChildren(...cfg.warnings.map((w) => mkEl("li", "", w)));
    configWarningsEl.hidden = infoWarnings === 0;

    buildSuggestOptions(cfg);
    buildAgents(cfg);
    buildReviews(cfg);
    buildMergeInto(cfg);
    buildTargetBranches(cfg);
    restored = null;
    updateSuggestPreviewState();
    serverBlocked = "";
    configLoaded = true;
    reviewsLoadingEl.hidden = true;
    scheduleArgvPreview();
  }

  function buildSuggestOptions(cfg) {
    fileSignalName = cfg.suggest.fileSignalName;
    repopulateSelect(suggestAgentEl, [
      ["", "Default"],
      [fileSignalName, fileSignalName],
      ...cfg.suggest.agents.map((label) => [label, label]),
    ]);
  }

  function updateSuggestPreviewState() {
    // The default suggester (empty value) IS the file-signal suggester,
    // so previewing is available before anything is selected.
    var isFileSignal = suggestAgentEl.value === "" || suggestAgentEl.value === fileSignalName;
    suggestPreviewBtnEl.disabled = !isFileSignal;
    suggestNoteEl.hidden = isFileSignal;
  }

  // Agent marks: still, at every size. A mark is identity, never a status
  // light: the lane row, its review name, and its token rate already show
  // where an agent is working, so a review ending does not pop, shake, or
  // stagger the marks and rows that carry it. The one motion left is the
  // switch thumb under .switch, whose travel is the state itself.
  var SVG_NS = "http://www.w3.org/2000/svg";
  var markSeq = 0;

  function svgEl(name, attrs) {
    var el = document.createElementNS(SVG_NS, name);
    for (var k in attrs) {
      el.setAttribute(k, attrs[k]);
    }
    return el;
  }

  // The mark for one agent: its vendor logo from logos.js, or a drawn
  // fallback for a tool that has none: the blade-and-arrow artwork of
  // mark.svg itself, slate chevrons over the path arrow, so an agent with
  // no vendor mark still shows this product's motif rather than the stock
  // overlapping-squares placeholder every dashboard ships. An agent label
  // can carry a model and effort
  // (tool:model@effort); the tool picks the logo. Gradient and mask ids are
  // renamed per copy so two copies of a logo never share one. logos.js is
  // async (see index.html), so a mark drawn before it lands shows the
  // fallback and is listed with its tool; upgradeMarks swaps the vendor SVG in
  // when the table arrives, and a failed logos.js leaves the fallback:
  // the mark is decoration beside the agent's name either way.
  var markWraps = [];
  function agentMark(label) {
    var tool = String(label || "")
      .split(":")[0]
      .split("@")[0];
    var wrap = document.createElement("span");
    wrap.className = "agent-ic";
    wrap.appendChild(logoSvg(tool) || fallbackMarkSvg());
    if (!window.LOGO_SVG) {
      markWraps.push({ tool: tool, el: wrap });
    }
    return wrap;
  }
  var logoSvgCache = new Map();
  function rewriteLogoIds(node, prefix) {
    if (node.attributes) {
      for (var i = 0; i < node.attributes.length; i++) {
        var attr = node.attributes[i];
        if (attr.value.includes("lobe-icons-")) {
          attr.value = attr.value.split("lobe-icons-").join(prefix);
        }
      }
    }
    for (var child = node.firstElementChild; child; child = child.nextElementSibling) {
      rewriteLogoIds(child, prefix);
    }
  }
  function logoSvg(tool) {
    var logos = window.LOGO_SVG || {};
    if (!Object.hasOwn(logos, tool)) {
      return null;
    }
    var raw = String(logos[tool]);
    var cached = logoSvgCache.get(tool);
    if (!cached || cached.raw !== raw) {
      var root = new DOMParser().parseFromString(raw, "image/svg+xml").documentElement;
      if (root?.nodeName !== "svg") {
        return null;
      }
      var template = document.importNode(root, true);
      template.setAttribute("aria-hidden", "true");
      cached = { raw: raw, el: template };
      logoSvgCache.set(tool, cached);
    }
    var svg = cached.el.cloneNode(true);
    rewriteLogoIds(svg, `m${++markSeq}-`);
    return svg;
  }
  function fallbackMarkSvg() {
    // mark.svg's artwork scaled to 24: the blade polygon and its two
    // mirrored chevron rows (muted), then the flat path arrow (accent).
    // Classes f1/f2 keep the muted/accent fills the stylesheet gives them.
    var svg = svgEl("svg", { viewBox: "0 0 128 128" });
    var row = svgEl("g", {});
    var blade = svgEl("g", {});
    blade.appendChild(svgEl("polygon", { points: "6,16 22,16 38,50 22,50", class: "f1" }));
    blade.appendChild(svgEl("polygon", { points: "6,16 22,16 30,33 22,50", class: "f1-lit" }));
    blade.appendChild(svgEl("polygon", { points: "22,16 38,50 30,50 18,26", class: "f1-shade" }));
    row.appendChild(blade);
    for (var dx = 24; dx <= 72; dx += 24) {
      var copy = blade.cloneNode(true);
      copy.setAttribute("transform", `translate(${dx} 0)`);
      row.appendChild(copy);
    }
    svg.appendChild(row);
    var mirror = row.cloneNode(true);
    mirror.setAttribute("transform", "translate(0 128) scale(1 -1)");
    svg.appendChild(mirror);
    svg.appendChild(
      svgEl("path", { d: "M4 60 H100 L93 50 L124 64 L93 78 L100 68 H4 Z", class: "f2" }),
    );
    svg.setAttribute("aria-hidden", "true");
    return svg;
  }
  function upgradeMarks() {
    for (var mark of markWraps) {
      var svg = logoSvg(mark.tool);
      if (svg) {
        mark.el.replaceChildren(svg);
      }
    }
    markWraps = [];
  }

  // A count is reported, not performed: it takes the value the run
  // reported, at once, so a polling tick never shows a number the run
  // never had. The meter bar likewise takes its share directly; both were
  // rolls and springs settling onto a reading that was already known.
  function setMeter(ok, bad) {
    // Math.max/min propagate NaN: a NaN share (0/0) would set width "NaN%",
    // which the browser drops, leaving the previous frame's bar standing.
    // Missing is 0, as clamp01 does on the terminal dashboard.
    var okPct = Number.isFinite(ok) ? Math.max(0, Math.min(100, ok)) : 0;
    var badPct = Number.isFinite(bad) ? Math.max(0, Math.min(100, bad)) : 0;
    meterOkEl.style.width = `${okPct}%`;
    meterBadEl.style.width = `${badPct}%`;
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
    railAgentsEl.textContent = agentRowsState.length
      ? `${fmtCount(included)}/${fmtCount(agentRowsState.length)}`
      : "";
    // Bare "12/48" has no unit for a screen reader (4.1.2); the titles
    // here are hover-only, so name the counts on the buttons instead.
    railAgentsEl.parentElement.setAttribute(
      "aria-label",
      agentRowsState.length
        ? `Agents, ${fmtCount(included)} of ${fmtCount(agentRowsState.length)} included`
        : "Agents",
    );
    var off = (noSandboxEl.checked ? 1 : 0) + (yoloEl.checked ? 1 : 0) + (yesEl.checked ? 1 : 0);
    railOptionsEl.textContent = off ? `${fmtCount(off)} off` : "";
    railOptionsEl.parentElement.setAttribute(
      "aria-label",
      off
        ? `Options, ${fmtCount(off)} ${pluralCategory(off) === "one" ? "safeguard" : "safeguards"} off`
        : "Options",
    );
    railOptionsEl.classList.toggle("warn", off > 0);
    railOptionsEl.title = off
      ? fmtCount(off) +
        (pluralCategory(off) === "one" ? " safeguard is off" : " safeguards are off")
      : "";
  }

  function agentInput(kind, tool, value) {
    var el = document.createElement("input");
    el.type = "text";
    el.autocomplete = "off";
    el.spellcheck = false;
    el.placeholder = "Default";
    el.setAttribute("aria-label", `${kind} for agent ${tool}`);
    el.value = value;
    return el;
  }

  function buildAgents(cfg) {
    var previous = new Map(Object.entries((restored ?? formState()).agents));
    agentRowsState = [];
    agentRowsEl.textContent = "";
    for (var agent of cfg.agents) {
      var tool = agent.tool;
      var prior = previous.get(tool);

      var tr = document.createElement("tr");
      var includeEl = mkCheck(`Include agent ${tool}`, prior ? prior.include : true);
      tr.appendChild(tdWith(includeEl));

      var nameTd = document.createElement("td");
      nameTd.append(agentMark(tool), mkEl("span", "a-name", tool));
      if (agent.label !== tool) {
        nameTd.appendChild(mkEl("span", "a-label", agent.label));
      }
      if (agent.custom) {
        nameTd.appendChild(mkEl("span", "tag", "custom"));
        var template = agent.argvTemplate?.join(" ") || "n/a";
        nameTd.appendChild(mkEl("code", "a-template", `Argv template: ${template}`));
      }
      tr.appendChild(nameTd);

      var modelEl = agentInput("Model", tool, prior ? prior.model : "");
      var effortEl = agentInput("Effort", tool, prior ? prior.effort : "");
      tr.append(tdWith(modelEl), tdWith(effortEl));

      agentRowsEl.appendChild(tr);
      agentRowsState.push({
        tool: tool,
        trEl: tr,
        includeEl: includeEl,
        modelEl: modelEl,
        effortEl: effortEl,
      });
    }
    $("agentsEmpty").hidden = agentRowsState.length > 0;
    renderRail();
  }

  function buildMergeInto(cfg) {
    repopulateSelect(mergeIntoEl, branchPairs("Stay on current branch", cfg.branches));
  }

  // Semantic match: a curated phrase containing the whole query wins
  // outright; otherwise every query token must appear somewhere in the
  // review's folded haystack (name, summary, goal, sets, keywords,
  // phrases, layman line). Token order and extra words do not matter.
  function semanticMatch(entry, tokens, joined) {
    return (
      entry.phraseFolds.some((p) => p.includes(joined)) ||
      tokens.every((t) => entry.searchFold.includes(t))
    );
  }

  // The list is flat: one row per review, however many sets name it. A set
  // chip narrows the list to that set, the search narrows it further, and
  // "Select all shown" / "Clear all shown" act on what is left.
  var activeSet = "";
  var setChipButtons = [];

  function selectedReviewCount() {
    return reviewEntries.filter((e) => e.toggleEl.checked).length;
  }

  function refreshReviews() {
    var on = 0;
    var shown = 0;
    var total = reviewEntries.length;
    for (var i = 0; i < total; i++) {
      var e = reviewEntries[i];
      if (e.toggleEl.checked) {
        on++;
      }
      if (!e.rowEl.hidden) {
        shown++;
      }
    }
    setText(
      $("reviewCount"),
      !total
        ? ""
        : (shown === total ? "" : `Showing ${fmtCount(shown)} of ${fmtCount(total)}. `) +
            `${fmtCount(on)} of ${fmtCount(total)} selected.`,
    );
    railReviewsEl.textContent = total ? `${fmtCount(on)}/${fmtCount(total)}` : "";
    railReviewsEl.parentElement.setAttribute(
      "aria-label",
      total ? `Reviews, ${fmtCount(on)} of ${fmtCount(total)} selected` : "Reviews",
    );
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
    if (!reviewsEmptyEl.hidden) {
      // Name which narrowing hid every row, and give the way out on the
      // same line: clearing the search alone still hides rows a set chip
      // holds back, so the recovery clears both.
      var why = [];
      if (rawQuery) {
        why.push(`search “${reviewFilterEl.value.trim()}”`);
      }
      if (activeSet) {
        why.push(`set “${activeSet}”`);
      }
      reviewsEmptyTextEl.textContent = `No review matches${why.length ? ` (${why.join(" and ")})` : ""}.`;
      reviewsClearFilterEl.hidden = !(rawQuery || activeSet);
    }
    for (var c = 0; c < setChipButtons.length; c++) {
      setPressed(setChipButtons[c].el, setChipButtons[c].name === activeSet);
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

  function markSelectedRow(entry) {
    selectedEntry = entry;
    for (var { rowEl, nameEl } of reviewEntries) {
      var isSelected = rowEl === entry?.rowEl;
      rowEl.classList.toggle("selected", isSelected);
      // The selected row was carried by the inset bar and background
      // alone: a screen reader heard a row that looked chosen with no
      // chosen state (SC 4.1.2, 1.4.1). Expose it on the row and on its
      // name button, the control that moves focus into the detail.
      if (isSelected) {
        rowEl.setAttribute("aria-current", "true");
        nameEl.setAttribute("aria-current", "true");
      } else {
        rowEl.removeAttribute("aria-current");
        nameEl.removeAttribute("aria-current");
      }
    }
  }

  function clearSelection() {
    markSelectedRow(null);
    syncDetail();
  }

  function selectReview(entry) {
    markSelectedRow(entry);
    var review = entry.review;
    detailNameEl.textContent = review.name;
    detailLaymanEl.textContent = review.layman;
    detailLaymanEl.hidden = !review.layman;
    $("detailSummary").textContent = review.summary || "n/a";
    $("detailDesc").textContent = review.desc || "n/a";
    $("detailOrigin").textContent = review.origin;
    $("detailSets").textContent = entry.groups.join(", ");
    detailIncludeEl.checked = entry.toggleEl.checked;
    promptOutputEl.textContent = "";
    promptOutputEl.hidden = true;
    promptCopyBtnEl.disabled = true;
    promptStatusEl.textContent = "";
    syncDetail();
  }

  function setChip(name, label, count) {
    var btn = mkBtn("", label);
    // The visible count is visual context; name the total so a screen
    // reader hears "Acme, 12 reviews" through the pressed state (4.1.2).
    btn.setAttribute("aria-label", `${label}, ${fmtCount(count)} reviews`);
    var n = mkEl("span", "n");
    n.setAttribute("aria-hidden", "true");
    n.textContent = fmtCount(count);
    btn.appendChild(n);
    btn.addEventListener("click", () => {
      activeSet = activeSet === name ? "" : name;
      applyFilter();
    });
    setChipsEl.appendChild(btn);
    setChipButtons.push({ name: name, el: btn });
  }

  function buildReviewRow(entry, checked) {
    var review = entry.review;
    var rowEl = document.createElement("li");
    var toggleEl = mkCheck(`Include review ${review.name}`, checked);

    // The name is a real button: it is the keyboard's way into the detail.
    var nameEl = mkBtn("r-name", review.name);
    nameEl.title = review.name;

    // The summary is a real button, not a span with a click handler: the row's
    // click area already opened the detail for a pointer, but a span gave a
    // keyboard reader no way in from the text they were reading (SC 2.1.1).
    // The accessible name carries the action and the full summary (SC 4.1.2,
    // 1.4.13), since the visible text may be cut with an ellipsis.
    var summaryEl = mkBtn("r-sum", review.summary || "n/a");
    summaryEl.title = summaryEl.textContent;
    summaryEl.setAttribute(
      "aria-label",
      `Show details for ${review.name}: ${summaryEl.textContent}`,
    );
    rowEl.append(toggleEl, nameEl, summaryEl);

    entry.toggleEl = toggleEl;
    entry.rowEl = rowEl;
    entry.nameEl = nameEl;
    entry.searchFold = fold(
      [
        ...entry.groups,
        review.name,
        review.summary,
        review.desc,
        ...review.sets,
        ...review.keywords,
        ...review.phrases,
        review.layman,
      ].join(" "),
    );
    entry.phraseFolds = review.phrases.map(fold);

    rowEl.addEventListener("click", (ev) => {
      if (ev.target === toggleEl) {
        return;
      }
      selectReview(entry);
      // The detail sits after the whole list in tab order: the name and the
      // summary take the reader there, and Close brings them back.
      if (ev.target === nameEl || ev.target === summaryEl) {
        detailNameEl.focus();
      }
    });
    reviewGroupsEl.appendChild(rowEl);
  }

  function buildReviews(cfg) {
    var wasOn = new Map(Object.entries((restored ?? formState()).reviews));
    // A review new to the list joins a full selection, not a chosen one.
    var allOn = ![...wasOn.values()].includes(false);
    var rememberedName = selectedEntry?.review.name;
    reviewGroupsEl.textContent = "";
    setChipsEl.textContent = "";
    setChipButtons = [];

    // A review appears once per set in the config, the first time with its
    // text; fold those into one entry that remembers every set naming it.
    var byName = new Map();
    for (var group of cfg.reviewGroups) {
      for (var review of group.reviews) {
        if (!byName.has(review.name)) {
          byName.set(review.name, { review: review, groups: [] });
        }
        byName.get(review.name).groups.push(group.name);
      }
    }
    // Locale-aware collation, as the CLI lists get from root collation:
    // byte order puts "Zebra" before "apple" and every accented or
    // non-Latin name after every ASCII one, and never returns 0, so two
    // spellings of one name order arbitrarily. localeCompare has no
    // locale argument here: the browser's own, next to the digits.
    reviewEntries = [...byName.values()].sort((a, b) => a.review.name.localeCompare(b.review.name));

    setChip("", "All", reviewEntries.length);
    for (var set of cfg.reviewGroups) {
      setChip(set.name, set.name, set.reviews.length);
    }
    if (!cfg.reviewGroups.some((g) => g.name === activeSet)) {
      activeSet = "";
    }
    for (var entry of reviewEntries) {
      buildReviewRow(entry, wasOn.get(entry.review.name) ?? allOn);
    }

    if (byName.has(rememberedName)) {
      selectReview(byName.get(rememberedName));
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
    var included = agentRowsState.filter((r) => r.includeEl.checked).length;
    var jobs = clampJobs(parseIntOr(jobsEl.value, 1));
    var loops = parseIntOr(maxLoopsEl.value, 0);
    var suggest = suggestOnEl.checked;
    return {
      count: on || (suggest ? 0 : total),
      reviews: on
        ? (on === total ? `all ${fmtCount(total)}` : `${fmtCount(on)} of ${fmtCount(total)}`) +
          (suggest ? " reviews and what the suggester picks" : " reviews")
        : suggest
          ? "the suggester chooses the reviews"
          : `no review selected, so all ${fmtCount(total)} run`,
      agents: included
        ? fmtCount(included) + (pluralCategory(included) === "one" ? " agent" : " agents")
        : "auto-detected agents",
      pace:
        (jobs > 1 ? `${fmtCount(jobs)} at a time` : "one at a time") +
        (onceEl.checked
          ? ""
          : loops > 0
            ? `, ${fmtCount(loops)}${pluralCategory(loops) === "one" ? " pass" : " passes"}`
            : ", repeating until stopped"),
      ...runEffects(
        ...[stackedEl, pushEl, commitEl, noSandboxEl, yoloEl].map((option) => option.checked),
      ),
    };
  }

  // What a run does with its changes, and what it asks about first.
  function runEffects(stacked, push, commit, noSandbox, yolo) {
    return {
      changes: stacked
        ? "Each review that changes something opens a stacked pull request."
        : push
          ? "Changes are committed and pushed."
          : commit
            ? "Changes are committed."
            : "Changes stay uncommitted in the working tree.",
      unsafe: [
        noSandbox ? "The write sandbox is off: nothing limits where agents can write." : "",
        yolo ? "Caution rules are off: agents are told to make bigger changes." : "",
      ].filter(Boolean),
      outward: [
        push && !stacked ? "Commits are pushed to the remote as the run goes." : "",
        stacked ? "Pull requests are opened as the run goes." : "",
      ].filter(Boolean),
    };
  }

  // Capitalise the first whole code point, with the browser's locale:
  // charAt(0) takes half a surrogate pair (a Deseret or emoji-led name),
  // and a bare toUpperCase takes the default locale's mapping (i stays i
  // under tr, where the sentence wants İ).
  function sentenceCase(s) {
    if (!s) {
      return s;
    }
    var first = String.fromCodePoint(s.codePointAt(0));
    return first.toLocaleUpperCase() + s.slice(first.length);
  }

  function renderSummary(withRail = true) {
    var s = summaryParts();
    var lead = sentenceCase(s.reviews);
    var text = `${lead}, shared across ${s.agents}, ${s.pace}. ${s.changes}`;
    // aria-live: rebuild only when the sentence changes, or every live
    // event re-announces it.
    if (runSummaryEl.textContent !== text + s.unsafe.map((u) => ` ${u}`).join("")) {
      runSummaryEl.replaceChildren(text, ...s.unsafe.map((u) => mkEl("span", "bad", ` ${u}`)));
    }
    if (withRail) {
      renderRail();
    }
  }

  function confirmRow(term, text) {
    var div = document.createElement("div");
    div.appendChild(mkEl("dt", "", term));
    div.appendChild(mkEl("dd", "", text));
    confirmListEl.appendChild(div);
  }

  function startRun() {
    if (effectiveBlockedText() || launchBusy || confirmDialogEl.open) {
      return;
    }
    var s = summaryParts();
    askOrLaunch({
      ...s,
      path: "/api/v1/runs",
      body: { state: collectState() },
      command: argvPreviewEl.textContent,
      opener: launchBtnEl,
      agents: `${sentenceCase(s.agents)}, ${s.pace}.`,
      reviews: `${sentenceCase(s.reviews)}.`,
    });
  }

  // The command of the run on screen. The form is no record of it: it may have
  // been edited since, and a reload resets it.
  function runAgain() {
    var flags = ["--stacked-prs", "--push", "--commit", "--no-sandbox", "--yolo"];
    askOrLaunch({
      ...runEffects(...flags.map((flag) => live.argv.includes(flag))),
      path: "/api/v1/runs/current/again",
      body: { argv: live.argv },
      command: commandLine(live.argv),
      opener: liveRerunBtnEl,
      count: live.total || Number.POSITIVE_INFINITY,
      agents: `${[...live.lanes.keys()].join(", ") || "n/a"}.`,
      reviews: `${live.total ? fmtCount(live.total) : "n/a"} in the last run.`,
    });
  }

  // Asks first when the run is large, removes a safeguard, or reaches outside
  // this machine. A small run that keeps every safeguard starts at once.
  function askOrLaunch(run) {
    var warnings = run.unsafe.concat(run.outward);
    if (run.count <= 30 && !warnings.length) {
      launchRun(run);
      return;
    }
    pendingRun = run;
    confirmListEl.textContent = "";
    confirmRow("Reviews", run.reviews);
    confirmRow("Agents", run.agents);
    confirmRow("Changes", run.changes);
    confirmRow("Command", run.command);
    confirmWarnEl.replaceChildren(...warnings.map((w) => mkEl("li", "", w)));
    confirmGoEl.textContent = run.unsafe.length ? "Start with safeguards off" : "Start run";
    confirmGoEl.classList.toggle("unsafe", run.unsafe.length > 0);
    openDialog(confirmDialogEl, run.opener);
    confirmCancelEl.focus();
  }

  function showResult(title, text, opener) {
    $("resultTitle").textContent = title;
    $("resultOutput").textContent = text;
    if (!resultPanelEl.open) {
      openDialog(resultPanelEl, opener);
      resultCloseEl.focus();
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
    params.set("name", entry.review.name);
    params.set("dir", state.dir);
    params.set("prompt_dir", state.promptDir);
    params.set("timeout", state.timeout);
    params.set("yolo", state.yolo ? "1" : "0");
    params.set("max_fixes", state.maxFixes ?? "");
    params.set("max_fix_lines", state.maxFixLines ?? "");
    params.set("paths", state.paths.join(","));
    params.set("append", state.append);
    disableKeepingFocus(promptPreviewBtnEl, promptStatusEl);
    promptStatusEl.textContent = "Loading prompt...";
    apiGet(`/api/v1/config/prompt?${params.toString()}`)
      .then(
        (data) => {
          if (selectedEntry !== entry) {
            return;
          }
          promptOutputEl.textContent = data.prompt;
          promptOutputEl.hidden = false;
          promptCopyBtnEl.disabled = false;
          promptStatusEl.textContent = "";
        },
        (err) => {
          if (selectedEntry !== entry) {
            return;
          }
          promptOutputEl.textContent = "";
          promptOutputEl.hidden = true;
          promptCopyBtnEl.disabled = true;
          promptStatusEl.textContent = `Could not load prompt: ${err.message}`;
        },
      )
      .then(() => {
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
    } catch {
      ok = false;
    }
    document.body.removeChild(ta);
    return ok;
  }

  // Calls done(ok) once the clipboard write settles.
  function copyText(text, done) {
    if (navigator.clipboard?.writeText) {
      navigator.clipboard.writeText(text).then(
        () => done(true),
        () => done(fallbackCopy(text)),
      );
    } else {
      done(fallbackCopy(text));
    }
  }

  function copyToStatus(text, statusEl, okMsg, failMsg) {
    copyText(text, (ok) => {
      statusEl.textContent = ok ? okMsg : failMsg;
    });
  }

  function copyPrompt() {
    var text = promptOutputEl.textContent || "";
    if (!text) {
      return;
    }
    copyToStatus(
      text,
      promptStatusEl,
      "Prompt copied.",
      "Copy failed: select the prompt text and copy it manually.",
    );
  }

  function previewSuggestions() {
    var state = collectState();
    disableKeepingFocus(suggestPreviewBtnEl, suggestStatusEl);
    suggestStatusEl.textContent = "Loading suggestions...";
    apiPost("/api/v1/config/suggest-preview", {
      dir: state.dir,
      prompt_dir: state.promptDir,
      exclude: state.exclude,
    })
      .then(
        (data) => {
          if (state.dir !== currentConfigDir) {
            return; // another repository has loaded since
          }
          clearPendingSuggestions();
          for (var suggestion of data.suggestions) {
            var includeEl = mkCheck(`Include ${suggestion.name}`, true);
            pendingSuggestions.push({ name: suggestion.name, el: includeEl });
            var li = document.createElement("li");
            li.append(includeEl, mkEl("span", "suggestion-name", suggestion.name));
            if (suggestion.reason) {
              li.appendChild(mkEl("span", "suggestion-reason", suggestion.reason));
            }
            li.appendChild(
              mkEl("span", "suggestion-weight", `weight ${fmtCount(suggestion.weight)}`),
            );
            suggestListEl.appendChild(li);
          }
          suggestResultsEl.hidden = false;
          suggestApplyBtnEl.disabled = !pendingSuggestions.length;
          if (!pendingSuggestions.length) {
            suggestStatusEl.textContent =
              "No suggestions for this directory. The file-signal suggester reads project files: point the directory at a repository, then Reload config.";
          } else if (data.error) {
            suggestStatusEl.textContent = `Some signals could not be read: ${[...data.error].slice(0, 300).join("")}`;
          }
        },
        (err) => {
          clearPendingSuggestions();
          suggestStatusEl.textContent = `Could not preview suggestions: ${err.message}`;
        },
      )
      .then(updateSuggestPreviewState);
  }

  function applySuggestions() {
    if (!pendingSuggestions.length) {
      return;
    }
    var wanted = new Set(pendingSuggestions.filter((p) => p.el.checked).map((p) => p.name));
    if (!wanted.size) {
      suggestStatusEl.textContent = "Tick at least one suggestion to apply.";
      return;
    }
    // Apply replaces the selection: the ticked suggestions become the
    // checked reviews and everything else is cleared. A suggestion the list
    // does not hold cannot be checked, and if none of them is in the list
    // the selection is left alone: clearing it would run the default set.
    var matched = reviewEntries.filter((e) => wanted.has(e.review.name)).length;
    if (!matched) {
      suggestStatusEl.textContent =
        "None of the ticked suggestions is in the review list; the selection is unchanged.";
      return;
    }
    for (var entry of reviewEntries) {
      entry.toggleEl.checked = wanted.has(entry.review.name);
    }
    refreshReviews();
    scheduleArgvPreview();
    suggestStatusEl.textContent =
      `Selected ${matched}` +
      (pluralCategory(matched) === "one" ? " suggested review" : " suggested reviews") +
      " and cleared the rest.";
  }

  // Live run panel: the run as the server's event stream tells it, plus
  // pause/resume/finish/stop controls against that run.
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

  // One run's figures, which a web_state frame replaces whole.
  function newRunState() {
    return {
      runId: "",
      argv: [],
      lastCode: null,
      // Both on monoNow().
      startedAt: null,
      endedAt: null,
      total: 0,
      loop: 0,
      lanes: new Map(), // by agent
      runs: new Map(), // reviews in flight by worker, oldest first
      steps: new Map(), // what agents do outside a review, by worker
      reviews: new Map(),
      counts: {},
      tokens: 0,
    };
  }

  // The rest belongs to the page and outlives a run.
  var live = {
    ...newRunState(),
    es: null,
    // The stream dropped and the browser is reconnecting.
    lost: false,
    // Set by the first web_meta.
    greeted: false,
    running: false,
    finishing: false,
    stopping: false,
    paused: false,
    tab: "all",
    worker: 0,
    feed: [],
    feedMissed: false,
    feedPaused: false,
    feedFilter: "all",
    stopArmed: 0, // the timer that disarms Stop
  };

  // Every span is measured on the monotonic clock, never Date.now(): a
  // wall-clock step (NTP correction, manual change, laptop sleep across a DST
  // transition) would jump a lane's running time by the step.
  function monoNow() {
    return performance.now();
  }

  function fmtElapsed(ms) {
    if (!Number.isFinite(ms) || ms < 0) {
      ms = 0;
    }
    var s = Math.floor(ms / 1000);
    var h = Math.floor(s / 3600);
    var m = Math.floor((s % 3600) / 60);
    var sec = s % 60;
    return h > 0 ? `${fmtCount(h)}:${fmtPad2(m)}:${fmtPad2(sec)}` : `${fmtPad2(m)}:${fmtPad2(sec)}`;
  }

  // One row per agent.
  function liveLane(agent) {
    var lane = live.lanes.get(agent);
    if (!lane) {
      lane = { agent: agent, done: 0, failed: 0, tokens: 0 };
      live.lanes.set(agent, lane);
    }
    return lane;
  }

  function liveFailed(status) {
    return !!status && status !== "ok" && status !== "skipped" && status !== "interrupted";
  }

  function liveMarkReview(name, status, agent) {
    var rev = live.reviews.get(name);
    if (!rev) {
      rev = { runs: 0 };
      live.reviews.set(name, rev);
    }
    rev.status = status;
    rev.agent = agent || rev.agent;
    return rev;
  }

  function startReview(ev, elapsed) {
    var now = monoNow();
    var tokens = ev.tokens || 0;
    liveLane(ev.agent);
    // A retry starts without an end for the attempt it replaces, whose tokens
    // no other event counts.
    var replaced = live.runs.get(ev.lane || 0);
    if (replaced) {
      endReviews({ agent: replaced.agent, tokens: replaced.tokens }, 0);
    }
    live.runs.delete(ev.lane || 0);
    live.runs.set(ev.lane || 0, {
      agent: ev.agent,
      review: ev.review,
      attempt: ev.attempt || 1,
      start: now - elapsed,
      tokens: tokens,
      rate: 0,
      // The rate window opens with the review, or now for one that had already
      // reported before this page connected.
      lastTokens: tokens,
      lastAt: tokens ? now : now - elapsed,
    });
    liveMarkReview(ev.review, "running", ev.agent);
  }

  // An agent that commits, or resolves a conflict, has a row that says so. It
  // reports no tokens before it ends, and counts as no review.
  function startStep(step, agent, lane, review, elapsed) {
    liveLane(agent);
    live.steps.set(lane || 0, {
      agent: agent,
      review: review ? `${step}: ${review}` : step,
      attempt: 1,
      start: monoNow() - elapsed,
      tokens: 0,
      rate: 0,
    });
  }

  // Counts a review that ended runs times with one outcome. What has no status
  // is no outcome, so only its tokens count: a step, an attempt that a retry
  // replaced, or publication metadata recovered without an agent.
  function endReviews(ev, runs) {
    var lane = ev.agent ? liveLane(ev.agent) : { done: 0, failed: 0, tokens: 0 };
    lane.tokens += ev.tokens || 0;
    live.tokens += ev.tokens || 0;
    if (!ev.status) {
      return;
    }
    if (ev.status !== "interrupted") {
      lane.done += runs;
    }
    if (liveFailed(ev.status)) {
      lane.failed += runs;
    }
    live.counts[ev.status] = (live.counts[ev.status] || 0) + runs;
    var still = agentRunning(ev.review);
    liveMarkReview(ev.review, still ? "running" : ev.status, still || ev.agent).runs += runs;
  }

  // The agent running name now, if one is. A split or weighted review is on
  // several workers at once.
  function agentRunning(name) {
    return [...live.runs.values()].find((run) => run.review === name)?.agent;
  }

  // Tokens per second over the last half second or more, blended as the
  // terminal's sampleRate does. A report that shows no growth measures nothing,
  // so the last rate stands. The window is this page's clock at arrival: the
  // server's stamps step with its wall clock.
  function sampleRate(run, tokens) {
    run.tokens = tokens;
    var t = monoNow();
    var span = (t - run.lastAt) / 1000;
    if (span < 0.5) {
      return;
    }
    if (tokens > run.lastTokens) {
      var rate = (tokens - run.lastTokens) / span;
      run.rate = run.rate > 0 ? 0.6 * run.rate + 0.4 * rate : rate;
    }
    run.lastTokens = tokens;
    run.lastAt = t;
  }

  var liveFeedSeq = 0;

  function pushLiveFeed(line) {
    line.seq = ++liveFeedSeq;
    live.feed.push(line);
    if (live.feed.length > 300) {
      live.feed.shift();
    }
  }

  // The feed rows on screen, keyed by seq, so a render removes only evicted
  // head rows and appends only new tail lines. Rebuilding the list would
  // destroy any row a reader's focus or selection sits on and force a screen
  // reader to re-announce or drop its place (WCAG 2.4.3, 4.1.3).
  var liveFeedRows = new Map();
  var liveFeedKey = "";
  // The last seq a render has seen.
  var liveFeedDrawn = 0;

  function liveFeedMatches(line) {
    return (
      (!live.worker || line.lane === live.worker) &&
      (live.feedFilter !== "err" || line.kind === "Error" || line.kind === "Result")
    );
  }

  function feedLineText(line) {
    // The "!" says error without relying on the colour.
    return (
      (line.kind === "Error" ? "! " : "") +
      line.text +
      (line.repeat > 1 ? ` (x${fmtCount(line.repeat)})` : "")
    );
  }

  // The feed follows its tail until the reader scrolls away from it: moving the
  // scroll position under them makes earlier lines unreadable (WCAG 2.2.2). A
  // list behind Configure has no height, and says nothing about the reader.
  var liveFeedFollow = true;
  liveFeedEl.addEventListener("scroll", () => {
    if (liveFeedEl.clientHeight) {
      liveFeedFollow =
        liveFeedEl.scrollHeight - liveFeedEl.scrollTop - liveFeedEl.clientHeight < 48;
    }
  });

  function drawLiveFeed(rebuild) {
    if (rebuild) {
      liveFeedEl.textContent = "";
      liveFeedRows.clear();
      liveFeedDrawn = 0;
      liveFeedFollow = true;
    }
    var firstSeq = live.feed.length ? live.feed[0].seq : Number.POSITIVE_INFINITY;
    for (var [seq, row] of liveFeedRows) {
      if (seq >= firstSeq) {
        break;
      }
      row.remove();
      liveFeedRows.delete(seq);
    }
    var frag = null;
    for (var line of live.feed) {
      if (line.seq > liveFeedDrawn && liveFeedMatches(line)) {
        var li = document.createElement("li");
        li.setAttribute("data-k", line.kind);
        li.append(mkEl("span", "who", line.review), mkEl("span", "txt", feedLineText(line)));
        liveFeedRows.set(line.seq, li);
        if (!frag) {
          frag = document.createDocumentFragment();
        }
        frag.appendChild(li);
      }
    }
    if (frag) {
      liveFeedEl.appendChild(frag);
    }
    liveFeedDrawn = liveFeedSeq;
    return !!frag || rebuild;
  }

  function renderLiveFeed() {
    if (live.feedPaused) {
      return;
    }
    // A changed filter or worker is a new list, and so is another run's feed,
    // which clears the key.
    var key = `${live.feedFilter}|${live.worker}`;
    var drew = false;
    if (key !== liveFeedKey || liveFeedDrawn !== liveFeedSeq) {
      drew = drawLiveFeed(key !== liveFeedKey);
      liveFeedKey = key;
    }
    if (liveFeedFollow && drew) {
      liveFeedEl.scrollTop = liveFeedEl.scrollHeight;
    }
    // A narrowed feed that matches nothing is blank under a heading that
    // promises lines: name the narrowing and the way back, as the Reviews
    // empty state does, instead of leaving the reader to guess whether
    // agents are quiet or the filter hid every line.
    var empty = "";
    if (liveFeedRows.size === 0) {
      if (live.feed.length > 0) {
        empty = live.worker
          ? "No lines from this worker yet. Show all workers to see every line."
          : "No results or errors yet. Show All to see every line.";
      } else if (live.feedMissed) {
        empty = "Lines from before this page connected are not shown.";
      } else {
        empty = live.running ? "No agent output yet." : "No agent output this run.";
      }
    }
    setText(liveFeedEmptyEl, empty);
    liveFeedEmptyEl.hidden = !empty;
  }

  // The stream's first frames, and the first ones of every launch: the run as it
  // stands, in place of whatever this page counted. A page that opens, reloads
  // or reconnects during a run gets its figures here.
  function applyLiveState(st) {
    if (!st.run_id || st.run_id !== live.runId) {
      // Another run: what the reader set up for the last one goes with it.
      live.feed = [];
      liveFeedKey = "";
      live.feedMissed = st.done.length + st.running.length > 0;
      live.worker = 0;
      live.tab = "all";
      $("clearWorker").hidden = true;
      live.feedPaused = false;
      liveFeedPauseBtnEl.textContent = "Pause feed";
      setPressed(liveFeedPauseBtnEl, false);
      setLiveFeedFilter("all");
      liveReviewRows.clear();
      liveStatusEl.textContent = "";
      panel.open = false;
    }
    var now = monoNow();
    Object.assign(live, newRunState(), {
      runId: st.run_id,
      argv: st.argv,
      lastCode: st.exit_code,
      startedAt: now - st.elapsed_ms,
      endedAt: st.exit_code === null ? null : now,
      total: st.total,
      loop: st.loop,
    });
    if (st.exit_code !== null) {
      liveStatusEl.textContent = st.error;
    }
    liveAgentsBodyEl.textContent = "";
    for (var agent of st.agents) {
      liveLane(agent);
    }
    for (var done of st.done) {
      endReviews(done, done.runs);
    }
    for (var run of st.running) {
      startReview(run, run.elapsed_ms);
    }
    for (var s of st.steps) {
      startStep(s.step, s.agent, s.lane, s.review, s.elapsed_ms);
    }
  }

  function applyLiveMeta(ev) {
    live.running = ev.running;
    live.finishing = ev.finishing;
    live.stopping = ev.stopping;
    live.paused = ev.paused;
    live.runId = ev.run_id;
    // A page opened during a run opens on it.
    if (live.running && !live.greeted) {
      switchSection("live");
    }
    live.greeted = true;
    renderBlocked(false);
    renderLive();
  }

  // A dropped step_end is made up for by what follows it.
  var AFTER_STEP = ["step_end", "review_start", "commit", "merge"];
  var liveFeedDirty = false;
  var liveAgentsDirty = false;
  var liveReviewsDirty = false;
  var liveFullDirty = false;

  function applyLiveEvent(ev) {
    if (AFTER_STEP.includes(ev.ev)) {
      live.steps.delete(ev.lane || 0);
    }
    var kind = ev.ev;
    switch (kind) {
      case "web_state":
        applyLiveState(ev);
        break;
      case "web_meta":
        applyLiveMeta(ev);
        break;
      case "web_done":
        live.lastCode = ev.exit_code;
        live.endedAt = monoNow();
        // In place of "Stopping…" or "Finishing…", why the run failed when
        // its reviews do not say. "Run started." under Start run would
        // outlive the run otherwise.
        liveStatusEl.textContent = ev.error;
        footerStatusEl.textContent = "";
        // The run may have left the tree dirty, which a launch can refuse.
        if (configLoaded) {
          scheduleArgvPreview();
        }
        break;
      case "run_start":
        live.total = ev.total || 0;
        for (var agent of ev.agents || []) {
          liveLane(agent);
        }
        break;
      case "loop_start":
        live.loop = ev.loop || live.loop;
        live.total = ev.total || live.total;
        break;
      case "review_start":
        startReview(ev, 0);
        break;
      case "step_end":
        endReviews(ev, 0);
        break;
      case "step_start":
        startStep(ev.text, ev.agent, ev.lane, ev.review, 0);
        break;
      case "usage": {
        var run = live.runs.get(ev.lane || 0);
        if (run) {
          sampleRate(run, ev.tokens || 0);
        }
        break;
      }
      case "review_end":
        if (ev.status === "interrupted" && !ev.prompt_sha256) {
          break; // a stop reached it before it started
        }
        live.runs.delete(ev.lane || 0);
        endReviews(ev, 1);
        break;
      case "merge":
      case "pull_request":
        if (ev.agent && ev.status !== "ok") {
          // The review had passed, but its work did not land.
          endReviews({ ...ev, status: "ok" }, -1);
          endReviews(ev, 1);
        }
        break;
      case "log":
        pushLiveFeed({
          lane: ev.lane,
          text: ev.text || "",
          kind: ev.line_kind ? liveKindNames[ev.line_kind] : "Result",
          review: "runner",
        });
        break;
      case "output":
        pushLiveFeed({
          lane: ev.lane,
          text: ev.text || "",
          kind: liveKindNames[ev.line_kind || 0] || "Plain",
          review: ev.review || "",
          repeat: ev.repeat || 0,
        });
        break;
    }
    if (kind === "output" || kind === "log") {
      liveFeedDirty = true;
    } else if (kind === "usage") {
      liveAgentsDirty = true;
      liveFullDirty = true;
    } else {
      liveFeedDirty = true;
      liveAgentsDirty = true;
      liveReviewsDirty = true;
      liveFullDirty = true;
    }
    // Out of sight only the tab title is drawn, which these never change.
    if (runShown() || (kind !== "output" && kind !== "usage")) {
      scheduleLiveRender();
    }
  }

  function setText(el, text) {
    if (el.textContent !== text) {
      el.textContent = text;
    }
  }

  // A lane's row is built once and then only its text changes, so the
  // columns hold their place between ticks.
  function laneRow(lane) {
    if (lane.ui) {
      return lane.ui;
    }
    var tr = document.createElement("tr");
    var cells = [];
    for (var c = 0; c < 7; c++) {
      var td = mkEl("td", c >= 2 ? "num" : "");
      tr.appendChild(td);
      cells.push(td);
    }
    cells[0].append(agentMark(lane.agent), mkEl("span", "", lane.agent));
    cells[0].title = lane.agent;
    liveAgentsBodyEl.appendChild(tr);
    lane.ui = { tr: tr, cells: cells };
    return lane.ui;
  }

  // A measured rate always shows a figure: rounding one to 0 would read as an
  // idle agent.
  function fmtRate(rate) {
    if (!(rate > 0)) {
      return "n/a";
    }
    return fmtCount(rate >= 10 ? Math.round(rate) : Math.max(Math.round(rate * 10) / 10, 0.1));
  }

  function renderLiveAgents() {
    var byAgent = new Map();
    for (var r of live.runs.values()) {
      var list = byAgent.get(r.agent);
      if (list) {
        list.push(r);
      } else {
        byAgent.set(r.agent, [r]);
      }
    }
    for (var s of live.steps.values()) {
      var slist = byAgent.get(s.agent);
      if (slist) {
        slist.push(s);
      } else {
        byAgent.set(s.agent, [s]);
      }
    }
    for (var lane of live.lanes.values()) {
      var ui = laneRow(lane);
      var runs = byAgent.get(lane.agent) || [];
      var oldest = runs[0];
      var work = "—";
      if (oldest) {
        work =
          oldest.review +
          (oldest.attempt > 1 ? ` ↻${fmtCount(oldest.attempt)}` : "") +
          (runs.length > 1 ? ` +${fmtCount(runs.length - 1)}` : "");
      }
      var tokens = lane.tokens;
      var rate = 0;
      for (var run of runs) {
        tokens += run.tokens;
        rate += run.rate;
      }
      setText(ui.cells[1], work);
      var title = runs.length > 1 ? runs.map((r) => r.review).join(", ") : work;
      if (ui.cells[1].title !== title) {
        ui.cells[1].title = title;
      }
      setText(ui.cells[2], oldest ? fmtElapsed(monoNow() - oldest.start) : "—");
      setText(ui.cells[3], fmtCount(lane.done));
      setText(ui.cells[4], fmtCount(lane.failed));
      ui.cells[4].classList.toggle("bad", lane.failed > 0);
      setText(ui.cells[5], fmtTokens(tokens));
      setText(ui.cells[6], fmtRate(rate));
      ui.tr.classList.toggle("idle", !oldest);
    }
  }

  // An agent that reports no tokens has not used none.
  function fmtTokens(n) {
    return n > 0 ? fmtCount(n) : "n/a";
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
    LIVE_TABS.forEach(([key, label]) => {
      var btn = mkBtn("", label);
      var n = mkEl("span", "n");
      n.setAttribute("aria-hidden", "true");
      btn.appendChild(n);
      btn.addEventListener("click", () => {
        live.tab = key;
        renderLiveReviews();
      });
      liveTabsEl.appendChild(btn);
      liveTabButtons[key] = { el: btn, n: n };
    });
  }

  // Rows already built, keyed by review name, as the feed keeps its rows: a
  // render updates each shown row in place instead of destroying and recreating
  // every node, so focus or selection on a row survives and no layout pass
  // reflows a fresh list. A row hidden by the tab filter leaves the DOM but
  // keeps its nodes for when its tab shows it again.
  var liveReviewRows = new Map();

  function renderLiveReviews() {
    var tally = { all: 0, running: 0, failed: 0, ok: 0 };
    var shown = 0;
    var cursor = liveReviewListEl.firstElementChild;
    for (var [name, rev] of live.reviews) {
      var bucket = liveBucket(rev.status);
      tally.all++;
      if (Object.hasOwn(tally, bucket)) {
        tally[bucket]++;
      }
      if (live.tab !== "all" && live.tab !== bucket) {
        continue;
      }
      var row = liveReviewRows.get(name);
      if (!row) {
        var li = document.createElement("li");
        var st = mkEl("span", "st");
        var nm = mkEl("span", "nm");
        nm.title = name;
        var by = mkEl("span", "by");
        li.append(st, nm, by);
        row = { li: li, st: st, nm: nm, by: by };
        liveReviewRows.set(name, row);
      }
      if (row.li.getAttribute("data-s") !== rev.status) {
        row.li.setAttribute("data-s", rev.status);
      }
      var rowClass = bucket === "failed" ? "bad" : "";
      if (row.li.className !== rowClass) {
        row.li.className = rowClass;
      }
      setText(
        row.st,
        Object.hasOwn(STATUS_TEXT, rev.status) ? STATUS_TEXT[rev.status] : rev.status,
      );
      setText(row.nm, name);
      var byText = (rev.agent || "") + (rev.runs > 1 ? ` ×${fmtCount(rev.runs)}` : "");
      setText(row.by, byText);
      if (row.by.title !== byText) {
        row.by.title = byText;
      }
      // Cursor-diff in list order: skip already-positioned nodes and
      // only move/insert nodes that differ from cursor.
      if (cursor === row.li) {
        cursor = cursor.nextElementSibling;
      } else {
        liveReviewListEl.insertBefore(row.li, cursor);
      }
      shown++;
    }
    // Rows the tab now hides remain past the cursor; detach them while
    // keeping their cached nodes for the tab that shows them again.
    while (cursor) {
      var next = cursor.nextElementSibling;
      cursor.remove();
      cursor = next;
    }
    // A tab that matches nothing leaves the list blank under a heading that
    // says the run has reviews: name the tab and the way back to All on the
    // same line, the way the Configure empty state names its filter.
    if (tally.all > 0 && shown === 0) {
      var activeTab = liveTabButtons[live.tab];
      var tabName = activeTab.el.childNodes[0].textContent;
      setText(
        liveReviewEmptyEl,
        `No ${tabName.toLocaleLowerCase()} reviews. Show All to see every review.`,
      );
      liveReviewEmptyEl.hidden = false;
    } else if (tally.all === 0 && live.running) {
      setText(
        liveReviewEmptyEl,
        !live.runId && live.argv.includes("--suggest")
          ? "The suggester is choosing reviews."
          : "No reviews have started yet.",
      );
      liveReviewEmptyEl.hidden = false;
    } else {
      liveReviewEmptyEl.hidden = true;
    }
    for (var key in liveTabButtons) {
      var countText = fmtCount(tally[key]);
      setText(liveTabButtons[key].n, countText);
      // Name the tally: the visible count alone reads as a bare number
      // after the label, with no unit (WCAG 4.1.2).
      var ariaLabel = `${liveTabButtons[key].el.childNodes[0].textContent}, ${countText} reviews`;
      if (liveTabButtons[key].el.getAttribute("aria-label") !== ariaLabel) {
        liveTabButtons[key].el.setAttribute("aria-label", ariaLabel);
      }
      setPressed(liveTabButtons[key].el, live.tab === key);
      liveTabButtons[key].el.classList.toggle("bad", key === "failed" && tally.failed > 0);
    }
  }

  function renderLiveElapsed() {
    setText(
      liveElapsedEl,
      live.startedAt === null ? "n/a" : fmtElapsed((live.endedAt ?? monoNow()) - live.startedAt),
    );
  }

  // Finished, failed and running counts, and the denominator when the run
  // reported one. The total is per pass, so it scales with the pass number;
  // without one there is no share to show and the bar stays hidden. An
  // interrupted review ran and did not finish.
  function liveTotals() {
    var t = { done: 0, failed: 0, running: live.runs.size, tokens: live.tokens, of: 0, left: 0 };
    var cut = live.counts.interrupted || 0;
    for (var k in live.counts) {
      t.done += k === "interrupted" ? 0 : live.counts[k];
      if (liveFailed(k)) {
        t.failed += live.counts[k];
      }
    }
    for (var run of live.runs.values()) {
      t.tokens += run.tokens;
    }
    if (live.total > 0) {
      t.of = Math.max(live.total * Math.max(live.loop, 1), t.done + cut);
      t.left = t.of - t.done - cut - t.running;
    }
    return t;
  }

  // Nothing is drawn behind Configure or in a background tab, where it paints
  // nothing anyone can see: the next visible render draws from state, which
  // renderSection and the visibilitychange listener supply.
  function isHidden(el) {
    for (var n = el; n; n = n.parentElement) {
      if (n.hidden) {
        return true;
      }
    }
    return false;
  }

  function runShown() {
    return currentSection === "live" && !document.hidden;
  }

  var liveRenderTimer = null;
  function scheduleLiveRender() {
    if (liveRenderTimer) return;
    liveRenderTimer = setTimeout(() => {
      liveRenderTimer = null;
      if (liveFullDirty || liveAgentsDirty || liveReviewsDirty) {
        liveFeedDirty = liveAgentsDirty = liveReviewsDirty = liveFullDirty = false;
        renderLive();
      } else if (liveFeedDirty) {
        liveFeedDirty = false;
        if (runShown()) {
          renderLiveFeed();
        }
      }
    }, 120);
  }

  // The clocks on screen need a tick between events, and an open controls panel
  // the run's current settings. Nothing else does, so with no live run in view
  // no timer runs.
  var liveTickTimer = null;
  var liveTicks = 0;
  function armLiveTick() {
    var on = live.running && !live.lost && runShown();
    if (on && !liveTickTimer) {
      liveTickTimer = setInterval(() => {
        renderLiveElapsed();
        renderLiveAgents();
        if (++liveTicks % 2 === 0) {
          refreshControls(false);
        }
      }, 1000);
    } else if (!on && liveTickTimer) {
      clearInterval(liveTickTimer);
      liveTickTimer = null;
    }
  }

  function renderLive() {
    var t = liveTotals();
    var state = "No run";
    var ds = "";
    if (live.running && live.lost) {
      state = "Connection lost";
      ds = "bad";
    } else if (live.running && live.stopping) {
      state = "Stopping";
      ds = "paused";
    } else if (live.running && live.paused) {
      state = "Paused";
      ds = "paused";
    } else if (live.running && live.finishing) {
      state = "Finishing";
      ds = "paused";
    } else if (live.running) {
      state = live.runId ? "Running" : "Starting";
      ds = "running";
    } else if (live.lastCode !== null) {
      if (t.failed > 0) {
        state = `Finished with failures (exit ${live.lastCode})`;
        ds = "bad";
      } else if (live.lastCode !== 0) {
        state = `Ended early (exit ${live.lastCode})`;
        ds = "bad";
      } else {
        state = "Finished";
        ds = "done";
      }
    }
    var hasRun = live.running || live.startedAt !== null;
    var progress = t.of ? `${fmtCount(t.done)} of ${fmtCount(t.of)}` : fmtCount(t.done);
    runBadgeEl.hidden = !live.running;
    // The tab says how the run is going while the reader is elsewhere, unless
    // it gave its stream up.
    var title = `${hasRun && (live.es || !document.hidden) ? `${(live.running ? `(${progress}) ` : "") + state} | ` : ""}gauntlet`;
    if (document.title !== title) {
      document.title = title;
    }
    armLiveTick();
    if (!runShown()) {
      return;
    }

    setText(liveStateEl, state);
    if (liveStateEl.getAttribute("data-state") !== ds) {
      liveStateEl.setAttribute("data-state", ds);
    }
    setText(liveRunIdEl, live.runId ? `run ${live.runId}` : "");
    setText(liveArgvEl, live.argv.length ? commandLine(live.argv) : "");
    liveEmptyEl.hidden = hasRun;
    liveBodyEl.hidden = !hasRun;
    // Read before the controls are disabled: a disabled button can lose focus.
    var focused = document.activeElement;
    var controlFocused =
      [livePauseBtnEl, liveFinishBtnEl, liveStopBtnEl].includes(focused) || panel.contains(focused);
    var ending = !live.running || live.finishing || live.stopping;
    panel.hidden = ending;
    if (panel.hidden && panel.open) {
      panel.open = false;
    }
    livePauseBtnEl.disabled = ending;
    setText(livePauseBtnEl, live.paused ? "Resume" : "Pause");
    var pausedAttr = live.paused ? "true" : "false";
    if (livePauseBtnEl.getAttribute("aria-pressed") !== pausedAttr) {
      livePauseBtnEl.setAttribute("aria-pressed", pausedAttr);
    }
    liveFinishBtnEl.disabled = ending;
    liveStopBtnEl.disabled = !live.running || live.stopping;
    if (!live.stopArmed) {
      setText(liveStopBtnEl, "Stop now");
      liveStopBtnEl.classList.remove("armed");
    }
    // The run controls leave with the run: three dead buttons beside the
    // outcome only ask to be clicked. A focused one that is hidden or
    // disabled, here or in Live controls, would drop keyboard focus to the
    // page (SC 2.4.3), so it moves to the button that is still of use.
    livePauseBtnEl.hidden = liveFinishBtnEl.hidden = liveStopBtnEl.hidden = !live.running;
    liveBackBtnEl.hidden = live.running;
    // A finished run is the ordinary case for the same command again, the
    // same ask the dashboard makes with r/y: Back to Configure edits the
    // form, Run again relaunches it as-is. Navigating back first would
    // leave the obvious next action a tab click away with nothing on
    // screen saying so.
    liveRerunBtnEl.hidden = !hasRun || live.running;
    if (controlFocused && (focused.disabled || isHidden(focused))) {
      (!live.running ? liveBackBtnEl : live.stopping ? liveStatusEl : liveStopBtnEl).focus();
    }

    setText(
      liveTitleEl,
      progress +
        (pluralCategory(t.done) === "one" && !t.of ? " review finished" : " reviews finished"),
    );
    liveMeterEl.hidden = !t.of;
    if (t.of) {
      var ofText = String(t.of);
      if (liveMeterEl.getAttribute("aria-valuemax") !== ofText) {
        liveMeterEl.setAttribute("aria-valuemax", ofText);
      }
      var doneAttr = String(t.done);
      if (liveMeterEl.getAttribute("aria-valuenow") !== doneAttr) {
        liveMeterEl.setAttribute("aria-valuenow", doneAttr);
      }
      // Name/text value: bare numbers read as "5" with no unit (4.1.2).
      var valueText = `${fmtCount(t.done)} of ${fmtCount(t.of)} reviews finished, ${fmtCount(t.failed)} failed`;
      if (liveMeterEl.getAttribute("aria-valuetext") !== valueText) {
        liveMeterEl.setAttribute("aria-valuetext", valueText);
      }
      setMeter((100 * (t.done - t.failed)) / t.of, (100 * t.failed) / t.of);
    }
    setText(statDoneEl, fmtCount(t.done));
    setText(statFailEl, fmtCount(t.failed));
    statFailEl.classList.toggle("bad", t.failed > 0);
    setText(statRunEl, fmtCount(t.running));
    setText(statTokEl, fmtTokens(t.tokens));
    setText(
      liveWaitingEl,
      t.left > 0 ? `${fmtCount(t.left)} not started${live.running ? " yet" : ""}.` : "",
    );
    renderLiveElapsed();
    renderLiveAgents();
    renderLiveReviews();
    renderLiveFeed();
  }

  // One stream per page, held open between runs. Every connection starts with
  // the run as it stands, so reconnecting loses nothing but feed lines.
  function connectLive() {
    if (live.es) {
      return;
    }
    live.es = new EventSource("/api/v1/runs/current/events");
    live.es.onopen = () => {
      live.lost = false;
      // web_state brings the run back, unless the server is another one.
      Object.assign(live, newRunState(), { runId: live.runId });
    };
    live.es.onmessage = (msg) => applyLiveEvent(JSON.parse(msg.data));
    live.es.onerror = () => {
      live.lost = true;
      renderLive();
      // The browser retries a dropped connection itself, but not a refused one.
      if (live.es.readyState === EventSource.CLOSED) {
        live.es = null;
        if (!document.hidden) {
          setTimeout(connectLive, 5000);
        }
      }
    };
  }

  // A browser opens six connections to one server, and a stream keeps one: a
  // seventh page and every button on the others would wait for good. So of the
  // pages out of sight only the last to go keeps its stream, for its title. It
  // takes the lock from the page before.
  var hidings = 0;
  function onVisibility() {
    connectLive();
    renderLive();
    if (!document.hidden) {
      return;
    }
    var hiding = ++hidings;
    navigator.locks
      .request("stream", { steal: true }, () => new Promise(() => {}))
      .catch(() => {
        if (document.hidden && hiding === hidings) {
          live.es?.close();
          live.es = null;
          renderLive();
        }
      });
  }
  document.addEventListener("visibilitychange", onVisibility);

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
    sending = false,
    // The action a first Apply click armed for confirmation, or null. Reset
    // and agent-remove discard operator state, so the TUI asks before acting
    // (controlConfirmable); this form asked nothing and dispatched on the
    // one click, like the live Stop button used to before it armed.
    confirming = null;

  function controlSection() {
    return section === "Reviews" && $("controlSets").checked ? "Review sets" : section;
  }

  // disarmControlConfirm takes an armed destructive ask back: the second
  // click is the confirmation, so any change of row, action, or value
  // between the ask and the click means the reader is composing something
  // else and the ask must not carry over onto it. Restores the button the
  // way renderLive restores Stop's label.
  function disarmControlConfirm() {
    if (!confirming) {
      return;
    }
    confirming = null;
    apply.textContent = "Apply";
    apply.classList.remove("unsafe");
  }

  function editAction() {
    disarmControlConfirm();
    var choice = menuState?.menu.Actions[action.selectedIndex];
    apply.disabled = !choice || sending || menuState.finished;
    target.parentElement.hidden = !choice?.TargetPrompt;
    value.parentElement.hidden = !choice?.Prompt;
    $("targetLabel").textContent = choice ? choice.TargetPrompt : "";
    $("valueLabel").textContent = choice ? choice.Prompt : "";
    // The visible label is server prose; the field's accessible name
    // stays stable so a re-render never renames the focused control
    // under the reader (SC 4.1.2, 3.3.2).
    target.setAttribute(
      "aria-label",
      choice?.TargetPrompt ? `Target: ${choice.TargetPrompt}` : "Target",
    );
    value.setAttribute("aria-label", choice?.Prompt ? `Value: ${choice.Prompt}` : "Value");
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
    var request = ++revision;
    if (!panel.open || panel.hidden || sending || !runShown()) {
      return;
    }
    var query = new URLSearchParams({ section: controlSection(), row: row.value });
    apiGet(`${controlPath}?${query}`)
      .then((data) => {
        if (request !== revision || panel.hidden) {
          return;
        }
        var menu = data.menu,
          rows = menu.Rows,
          actions = menu.Actions;
        var changed =
          !menuState || data.runId !== menuState.runId || menu.Selected !== menuState.menu.Selected;
        menuState = data;
        $("controlDir").textContent = data.dir + (data.finished ? " (finished)" : "");
        if (
          changed ||
          rows.length !== row.options.length ||
          rows.some((item, i) => item.ID !== row.options[i].value)
        ) {
          row.replaceChildren(...rows.map((item) => new Option(item.Summary, item.ID)));
          row.value = menu.Selected;
        } else {
          rows.forEach((item, i) => {
            row.options[i].text = item.Summary;
          });
        }
        row.parentElement.hidden = !rows.length;
        $("controlFeed").hidden = section !== "Workers" || !menu.Selected;
        $("controlDetails").textContent =
          menu.Details.join("\n") ||
          (section === "Workers"
            ? "No workers yet. A run in one checkout gets them at its next loop, once jobs is above 1."
            : "");
        $("controlHistory").textContent = data.history.join("\n") || "No changes yet.";
        if (changed) {
          action.replaceChildren(...actions.map((item) => new Option(item.Label, item.Action)));
          editAction();
        }
        apply.disabled = data.finished || !actions.length;
      })
      .catch((err) => {
        if (request === revision) {
          apply.disabled = true;
          controlStatus.textContent = err.message;
        }
      });
  }

  panel.addEventListener("toggle", () => refreshControls(true));
  $("controlTabs")
    .querySelectorAll("button")
    .forEach((button) => {
      button.addEventListener("click", () => {
        setPressed($("controlTabs").querySelector('[aria-pressed="true"]'), false);
        setPressed(button, true);
        section = button.textContent;
        $("controlSetsLabel").hidden = section !== "Reviews";
        row.replaceChildren();
        refreshControls(true);
      });
    });
  $("controlSets").addEventListener("change", () => {
    row.replaceChildren();
    refreshControls(true);
  });
  row.addEventListener("change", () => refreshControls(true));
  action.addEventListener("change", editAction);
  // Editing the target or value after the ask changes what the second
  // click would send, so it takes the ask back the way changing the
  // action does; the status line keeps the words until the next apply.
  $("controlForm").addEventListener("input", (event) => {
    if (event.target === target || event.target === value) {
      disarmControlConfirm();
    }
  });
  $("controlForm").addEventListener("submit", (event) => {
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
    // Reset and remove-agent discard operator state, so the first click
    // only asks, on the button and on the status line the TUI fills with
    // the same words; a second click within the same form state acts.
    // Changing the action, row, or value disarms (editAction above and
    // the input listener below), so the confirmation can never land on a
    // command the reader has since edited.
    if (
      (cmd.action === "reset" || cmd.action === "agent-remove") &&
      (!confirming ||
        confirming.action !== cmd.action ||
        confirming.target !== cmd.target ||
        confirming.value !== cmd.value)
    ) {
      confirming = cmd;
      apply.textContent = "Click again to confirm";
      apply.classList.add("unsafe");
      controlStatus.textContent = `${choice.Label}: press Apply again to confirm, or change the action to cancel.`;
      return;
    }
    disarmControlConfirm();
    // A refresh still under way would put the old menu back.
    revision++;
    sending = true;
    // The submit button holds focus on this path; disabling it in place
    // would drop focus to the body (SC 2.4.3). Land on the status line
    // that announces the apply, as the busy disables above do.
    disableKeepingFocus(apply, controlStatus);
    controlStatus.textContent = "Applying…";
    commandBox.hidden = true;
    // One key per Apply click, as the launch key: a retry of this POST
    // after a lost response replays the server's first answer instead
    // of applying an additive command (extend, review-once) twice.
    var controlKey = crypto.randomUUID();
    apiPost(
      controlPath,
      { runId: state.runId, dir: state.dir, command: cmd },
      { "Idempotency-Key": controlKey },
    )
      .then((result) => {
        if (menuState !== state) {
          return;
        }
        controlStatus.textContent = `${choice.Label} applied.`;
        if (result.command) {
          commandBox.value = result.command;
          commandBox.hidden = false;
          copyText(result.command, (ok) => {
            if (commandBox.value === result.command) {
              controlStatus.textContent = ok
                ? "Command copied."
                : "Select and copy the command below.";
            }
          });
        }
      })
      .catch((err) => {
        if (menuState === state) {
          controlStatus.textContent = err.message;
        }
      })
      .finally(() => {
        sending = false;
        refreshControls(false);
      });
  });

  $("controlFeed").addEventListener("click", () => {
    live.worker = Number(row.value);
    $("clearWorker").textContent = `Worker ${row.value} ×`;
    // "Worker 2 ×" has no verb for a screen reader; give it one (4.1.2).
    $("clearWorker").setAttribute("aria-label", `Show all workers (clearing worker ${row.value})`);
    $("clearWorker").hidden = false;
    renderLiveFeed();
    $("clearWorker").focus();
  });
  $("clearWorker").addEventListener("click", () => {
    live.worker = 0;
    $("clearWorker").hidden = true;
    liveFeedAllBtnEl.focus();
    renderLiveFeed();
  });

  function liveControl(action) {
    // Pause and Resume are the only live controls with no immediate note:
    // Finish and Stop say "Finishing…" / "Stopping…" before the POST
    // returns, Pause said nothing until the server replied, so a slow
    // round trip read as a dead click and invited a second press that
    // would resume a run the reader meant to pause.
    var pendingNote = action === "pause" ? "Pausing…" : action === "resume" ? "Resuming…" : "";
    if (pendingNote) {
      liveStatusEl.textContent = pendingNote;
    }
    // One key per click: a retried POST (lost response, proxy retry)
    // replays the first application instead of toggling a second time.
    var controlKey = crypto.randomUUID();
    return apiPost(`/api/v1/runs/current/${action}`, {}, { "Idempotency-Key": controlKey }).then(
      () => {
        // The new state itself arrives on the event stream.
        if (pendingNote && liveStatusEl.textContent === pendingNote) {
          liveStatusEl.textContent = "";
        }
        refreshControls(false);
      },
      (err) => {
        liveStatusEl.textContent = err.message;
      },
    );
  }

  function setLiveFeedFilter(f) {
    live.feedFilter = f;
    setPressed(liveFeedAllBtnEl, f === "all");
    setPressed(liveFeedErrBtnEl, f === "err");
    renderLiveFeed();
  }

  function launchRun(run) {
    launchBusy = true;
    renderBlocked();
    footerStatusEl.textContent = "Starting…";
    // One key per Start click: a retry of this POST after a lost response
    // replays the server's acceptance instead of starting the run twice.
    // A fresh click (launchBusy cleared) mints a new key.
    apiPost(run.path, run.body, { "Idempotency-Key": crypto.randomUUID() })
      .then(
        () => {
          // The run itself arrives on the event stream.
          connectLive();
          switchSection("live", true);
          footerStatusEl.textContent = "Run started.";
        },
        (err) => {
          showResult("The run did not start", err.message, run.opener);
          footerStatusEl.textContent = "The run did not start.";
        },
      )
      .then(() => {
        launchBusy = false;
        renderBlocked();
      });
  }

  function dryRun() {
    if (!configLoaded || effectiveBlockedText() || dryRunBusy) {
      return;
    }
    dryRunBusy = true;
    footerStatusEl.textContent = "Running dry run…";
    renderBlocked();
    apiPost("/api/v1/runs/dry-run", { state: collectState() })
      .then(
        (data) => {
          showResult("Dry run", data.output || commandLine(data.argv), launchBtnEl);
          footerStatusEl.textContent = "Dry run complete.";
        },
        (err) => {
          showResult("Dry run failed", err.message, launchBtnEl);
          footerStatusEl.textContent = "Dry run failed.";
        },
      )
      .then(() => {
        dryRunBusy = false;
        renderBlocked();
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
    return Array.from(document.querySelectorAll("[data-panel]")).some(
      (p) => p.getAttribute("data-panel") === name,
    )
      ? name
      : "reviews";
  }

  function renderSection(name, focusHeading) {
    var mode = name === "live" ? "run" : "configure";
    currentSection = name;
    if (mode === "configure") {
      lastConfigSection = name;
    }
    document.body.setAttribute("data-mode", mode);
    document.querySelectorAll(".modes [data-mode-btn]").forEach((btn) => {
      setPressed(btn, btn.getAttribute("data-mode-btn") === mode);
    });
    document.querySelectorAll("[data-section]").forEach((btn) => {
      setPressed(btn, btn.getAttribute("data-section") === name);
    });
    document.querySelectorAll("[data-panel]").forEach((panelEl) => {
      panelEl.hidden = panelEl.getAttribute("data-panel") !== name;
    });
    // Entering Run repaints it from state, and leaving it stops the clocks.
    renderLive();
    syncDetail();
    // The heading of the panel just shown takes focus when the switch was the
    // reader's own action: hiding the old panel can strand focus, and a
    // screen reader otherwise has no word that the page changed. The h2s are
    // tabindex="-1" for exactly this.
    if (focusHeading) {
      var heading = document.querySelector(`[data-panel="${name}"] h2`);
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
  window.addEventListener("focus", () => {
    if (configLoaded) {
      scheduleArgvPreview();
    }
  });

  window.addEventListener("hashchange", () => renderSection(sectionFromHash()));
  // The hash names the section, so the link moves focus without it.
  document.querySelector(".skip-link").addEventListener("click", (ev) => {
    ev.preventDefault();
    $("main").focus();
  });

  // Any state change refreshes the argv preview, debounced. The filter box
  // is view-local and the directory applies on Reload, so neither schedules.
  function onFieldEvent(ev, isChange) {
    if (ev.target === reviewFilterEl) {
      applyFilter();
      return;
    }
    // Neither does a field that acts on the live run.
    if (ev.target === dirInputEl || panel.contains(ev.target)) {
      renderBlocked();
      return;
    }
    if (isChange) {
      if (ev.target === jobsEl) {
        jobsEl.value = String(clampJobs(parseIntOr(jobsEl.value, 1)));
      }
      syncSwitches();
    }
    scheduleArgvPreview();
  }
  document.addEventListener("input", (ev) => onFieldEvent(ev, false));
  document.addEventListener("change", (ev) => onFieldEvent(ev, true));

  $("dirForm").addEventListener("submit", (ev) => {
    ev.preventDefault();
    loadConfig();
  });
  $("errorDismiss").addEventListener("click", hideError);

  document.querySelectorAll("[data-section]").forEach((btn) => {
    btn.addEventListener("click", () => switchSection(btn.getAttribute("data-section"), true));
  });
  document.querySelectorAll("[data-mode-btn]").forEach((btn) => {
    btn.addEventListener("click", () =>
      switchSection(btn.getAttribute("data-mode-btn") === "run" ? "live" : lastConfigSection, true),
    );
  });

  // A row's own checkbox, and the copy of it in the detail column.
  reviewGroupsEl.addEventListener("change", refreshReviews);
  detailIncludeEl.addEventListener("change", () => {
    if (!selectedEntry) {
      return;
    }
    selectedEntry.toggleEl.checked = detailIncludeEl.checked;
    refreshReviews();
  });
  function closeDetail() {
    var back = selectedEntry ? selectedEntry.nameEl : null;
    clearSelection();
    if (back) {
      back.focus();
    }
  }
  $("detailClose").addEventListener("click", closeDetail);
  // The detail is a drawer on a narrow viewport: Escape closes it the way
  // Close does, so the reader is never trapped behind a panel that covers
  // the list they came from. Focus returns to the row that opened it.
  reviewDetailEl.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape" || reviewDetailEl.hidden) {
      return;
    }
    closeDetail();
  });
  targetBranchEl.addEventListener("change", renderBranchCommands);
  $("branchCopyBtn").addEventListener("click", () =>
    withCurrentCommand(() => {
      if (branchCmdPreEl.textContent) {
        copyToStatus(
          branchCmdPreEl.textContent,
          branchCmdStatusEl,
          "Copied.",
          "Copy failed: select the commands and copy them manually.",
        );
      }
    }),
  );

  $("reviewsAllOn").addEventListener("click", () => setAllReviews(true));
  $("reviewsAllOff").addEventListener("click", () => setAllReviews(false));

  // Every review starts selected, and a selected one runs whatever the
  // suggester picks: left alone, it would choose nothing.
  suggestOnEl.addEventListener("change", () => {
    var on = suggestOnEl.checked;
    if (selectedReviewCount() === (on ? reviewEntries.length : 0)) {
      for (var entry of reviewEntries) {
        entry.toggleEl.checked = !on;
      }
      refreshReviews();
    }
  });
  suggestAgentEl.addEventListener("change", () => {
    updateSuggestPreviewState();
    if (suggestPreviewBtnEl.disabled) {
      clearPendingSuggestions();
    }
  });
  suggestPreviewBtnEl.addEventListener("click", previewSuggestions);
  suggestApplyBtnEl.addEventListener("click", applySuggestions);
  promptPreviewBtnEl.addEventListener("click", loadPromptPreview);
  promptCopyBtnEl.addEventListener("click", copyPrompt);

  // A press at the bound (1, or the CPU count the hint names) leaves the
  // value where it is, so without a line it reads as a dead button next to
  // a live one. In stack mode the whole stepper is inert: stacked PRs own
  // the job count, the way the TUI draws that row dim. footerStatus is the
  // page's feedback line, the one copy results and launch states use.
  function noteJobsBound(want) {
    if (stackedEl.checked) {
      footerStatusEl.textContent =
        "Jobs is off with stacked pull requests: turn those off to change it.";
    } else if (want < 1) {
      footerStatusEl.textContent = "Jobs is already at 1.";
    } else if (currentCpus > 0) {
      footerStatusEl.textContent = `Jobs is already at ${fmtCount(currentCpus)} (CPUs).`;
    }
  }
  function stepJobs(delta) {
    var want = parseIntOr(jobsEl.value, 1) + delta;
    var clamped = clampJobs(want);
    jobsEl.value = String(clamped);
    scheduleArgvPreview();
    if (stackedEl.checked || clamped !== want) {
      noteJobsBound(want);
    }
  }
  $("jobsDec").addEventListener("click", () => stepJobs(-1));
  $("jobsInc").addEventListener("click", () => stepJobs(1));
  reviewsClearFilterEl.addEventListener("click", () => {
    reviewFilterEl.value = "";
    activeSet = "";
    applyFilter();
    reviewFilterEl.focus();
  });

  livePauseBtnEl.addEventListener("click", () => {
    if (!live.running) {
      return;
    }
    liveControl(live.paused ? "resume" : "pause");
  });
  liveFinishBtnEl.addEventListener("click", () => {
    if (!live.running) {
      return;
    }
    liveStatusEl.textContent = "Finishing after current reviews…";
    liveControl("finish");
  });
  liveStopBtnEl.addEventListener("click", () => {
    if (!live.running) {
      return;
    }
    if (!live.stopArmed) {
      liveStopBtnEl.textContent = "Click again to stop";
      liveStopBtnEl.classList.add("armed");
      // The relabel alone is not reliably announced on a focused button.
      var armedNote = "Press Stop again within 3 seconds to stop the run.";
      liveStatusEl.textContent = armedNote;
      live.stopArmed = setTimeout(() => {
        if (liveStatusEl.textContent === armedNote) {
          liveStatusEl.textContent = "";
        }
        live.stopArmed = 0;
        renderLive();
      }, 3000);
      return;
    }
    clearTimeout(live.stopArmed);
    live.stopArmed = 0;
    liveStatusEl.textContent = "Stopping…";
    renderLive();
    liveControl("stop");
  });
  liveBackBtnEl.addEventListener("click", () => switchSection(lastConfigSection, true));
  liveRerunBtnEl.addEventListener("click", runAgain);
  liveFeedAllBtnEl.addEventListener("click", () => setLiveFeedFilter("all"));
  liveFeedErrBtnEl.addEventListener("click", () => setLiveFeedFilter("err"));
  liveFeedPauseBtnEl.addEventListener("click", () => {
    live.feedPaused = !live.feedPaused;
    // Name the pause and the lines it holds still, so a screen-reader user
    // who paused to read knows what stays put (WCAG 4.1.3). The unpaused
    // label stays short: it is the state the button is in most of the run.
    if (live.feedPaused) {
      var waiting = live.feed.filter(liveFeedMatches).length;
      liveFeedPauseBtnEl.textContent = `Feed paused (${fmtCount(waiting)} shown lines): Resume feed`;
    } else {
      liveFeedPauseBtnEl.textContent = "Pause feed";
      renderLiveFeed();
    }
    liveFeedPauseBtnEl.setAttribute("aria-pressed", live.feedPaused ? "true" : "false");
  });

  launchBtnEl.addEventListener("click", () => withCurrentCommand(startRun));
  dryRunBtnEl.addEventListener("click", dryRun);
  // A dialog opened over a disabled or hidden trigger (a failed launch's
  // result over the busy Start, a dry run's over its busy button) restores
  // focus to <body> on close, stranding a keyboard user at the document top
  // (SC 2.4.3). Return it to the opener's live successor instead: Start for
  // the confirm dialog, and the run controls for a result. Escape closes a
  // dialog without a click, so this answers the close, not the button.
  var dialogReturnFocus = null;
  function openDialog(dialog, ret) {
    dialogReturnFocus = ret;
    dialog.showModal();
  }
  function returnDialogFocus() {
    var ret = dialogReturnFocus;
    dialogReturnFocus = null;
    if (ret?.isConnected && !ret.disabled && ret.offsetParent !== null) {
      ret.focus();
    }
  }
  confirmDialogEl.addEventListener("close", returnDialogFocus);
  resultPanelEl.addEventListener("close", returnDialogFocus);
  resultCloseEl.addEventListener("click", () => resultPanelEl.close());
  confirmCancelEl.addEventListener("click", () => confirmDialogEl.close());
  confirmGoEl.addEventListener("click", () => {
    confirmDialogEl.close();
    launchRun(pendingRun);
  });
  argvCopyEl.addEventListener("click", () =>
    withCurrentCommand(() => {
      if (!argvCopyEl.disabled) {
        copyToStatus(
          argvPreviewEl.textContent,
          footerStatusEl,
          "Command copied.",
          "Copy failed: select the command and copy it manually.",
        );
      }
    }),
  );
  buildLiveTabs();
  restoreForm();
  syncSwitches();
  // logos.js is async: when it lands after agent marks were drawn with the
  // fallback, swap the vendor SVGs in.
  window.addEventListener("load", upgradeMarks);

  updateSuggestPreviewState();
  renderBlocked();

  renderSection(sectionFromHash());
  onVisibility();
  // Independent (config with no dir asks the server for its start directory,
  // the same value meta reports), so neither waits for the other.
  loadMeta();
  loadConfig();
})();
