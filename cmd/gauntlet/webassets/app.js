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
  var jobsHintEl = $("jobsHintText");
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
  var dryRunBusy = false;
  var previewTimer = null;
  var previewSeq = 0;
  var reviewEntries = [];
  var agentRowsState = [];
  var selectedEntry = null;
  var pendingSuggestions = [];
  var pendingSuggestionChecks = [];
  var hasLoadedReviews = false;

  // One browser-locale formatter for every count the page shows: tokens
  // grouped while finished counts did not, and both under a hard-coded
  // en-US that read 1,234,567 to a reader whose digits group as 1.234.567.
  // A missing Intl (an ancient engine) falls back to the plain digits the
  // counts showed before. Declared before the first render that can show
  // a count, so rail, chip, review, and live counts share it too.
  var countFormat = null;
  try {
    countFormat = new Intl.NumberFormat();
  } catch {
    countFormat = null;
  }
  function fmtCount(n) {
    return countFormat ? countFormat.format(n) : String(n);
  }
  function fmtTokens(n) {
    return fmtCount(n);
  }

  // Plural category from the browser's rules, beside the count above:
  // a binary n === 1 pick calls every non-1 count one form, but Russian,
  // Polish, and Arabic split few/many (Arabic also zero/two) and Japanese
  // has only other. Choose the English singular/plural pair by the
  // reported category; no PluralRules falls back to the binary pick.
  var pluralRules = null;
  try {
    pluralRules = new Intl.PluralRules();
  } catch {
    pluralRules = null;
  }
  function pluralCategory(n) {
    if (!pluralRules) {
      return n === 1 ? "one" : "other";
    }
    try {
      return pluralRules.select(n);
    } catch {
      return n === 1 ? "one" : "other";
    }
  }
  // Two-digit field through the browser-locale formatter, so an elapsed
  // clock shows the reader's digits (05 in Arabic-Indic digits, grouped
  // hours in `fmtCount`) instead of ASCII padding beside them.
  var pad2Format = null;
  try {
    pad2Format = new Intl.NumberFormat(undefined, { minimumIntegerDigits: 2 });
  } catch {
    pad2Format = null;
  }
  function fmtPad2(n) {
    return pad2Format ? pad2Format.format(n) : (n < 10 ? "0" : "") + n;
  }

  // A role="switch" checkbox must carry aria-checked in step with its
  // checked state; the native state alone is not exposed on the switch
  // role in every browser, so a screen reader announces no on/off (4.1.2).
  function syncSwitches(root) {
    var scope = root || document;
    var switches = scope.querySelectorAll('input[role="switch"]');
    for (var i = 0; i < switches.length; i++) {
      switches[i].setAttribute("aria-checked", switches[i].checked ? "true" : "false");
    }
  }

  // Whole-string integer read, not parseInt: parseInt("1e3") is 1 and
  // parseInt("12.9") truncates to 12, so a number field holding 1000 (the
  // browser spells it 1e3 at that magnitude) or 12.9 launched a different
  // budget than typed. Number reads the field whole; a non-finite or
  // fractional result is no integer (fallback), and a value past 2^53 has
  // already lost digits in the double, so it goes back as fallback rather
  // than as a rounded budget the server then clamps in silence.
  function parseIntOr(value, fallback) {
    if (typeof value === "number") {
      return Number.isSafeInteger(value) ? value : fallback;
    }
    var raw = String(value).trim();
    if (raw === "") {
      return fallback;
    }
    // Number reads hex ("0x10" as 16); the Go integer flags read decimal
    // (strconv with base 10 via the flag package), so a hex spelling must
    // not become a different count than the field shows.
    var lower = raw.toLowerCase();
    if (lower.indexOf("0x") === 0 || lower.indexOf("+0x") === 0 || lower.indexOf("-0x") === 0) {
      return fallback;
    }
    var n = Number(raw);
    return Number.isSafeInteger(n) ? n : fallback;
  }

  // usageLimitValue reads the usage-limit field whole: empty or
  // non-numeric (including a partial parse like "80abc", and an overflow
  // to Infinity like "1e400") is no limit, 0. A finite out-of-range
  // value is kept so the server names the 0..100 refusal.
  function usageLimitValue() {
    var raw = String(usageLimitEl.value).trim();
    if (raw === "") {
      return 0;
    }
    // Number reads hex ("0x50" as 80); the flag parser refuses that
    // spelling, so it is no limit here rather than an argv the server
    // must refuse.
    var lower = raw.toLowerCase();
    if (lower.indexOf("0x") === 0 || lower.indexOf("+0x") === 0 || lower.indexOf("-0x") === 0) {
      return 0;
    }
    var n = Number(raw);
    return Number.isFinite(n) ? n : 0;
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
  // The mark class is every Mn rune, as the Go SearchFold strips, not only
  // the Latin block: "a" plus U+20D0 (or a Hebrew point, a kana voicing
  // mark) decomposed and searched as "a" in the picker but not here. An
  // engine too old for property escapes rejects the literal at parse
  // time, so the class is built by RegExp and the Latin range stands when
  // the constructor refuses it.
  var MARK_RE = null;
  try {
    // biome-ignore lint/complexity/useRegexLiterals: a literal with property escapes is a parse error on old engines; the constructor is the fallback below.
    MARK_RE = new RegExp("\\p{Mn}", "gu");
  } catch {
    MARK_RE = /[\u0300-\u036f]/g;
  }
  function fold(value) {
    var s = String(value == null ? "" : value);
    try {
      MARK_RE.lastIndex = 0;
      s = s.normalize("NFD").replace(MARK_RE, "");
    } catch {
      /* normalize unavailable: filter on the raw string */
    }
    // One fold, spelled the way the Go SearchFold spells it on the
    // dashboard and in `gauntlet pick`: final sigma searches as sigma.
    // toLowerCase maps Σ->σ but leaves ς, so "ΟΣ" found the review and
    // "ος" did not, though they are one word. The long s and the micro
    // sign fold the same way there (Go folds by SimpleFold orbit):
    // toLowerCase leaves ſ and µ standing apart from s and μ, so a
    // name spelled with either was unfindable by its ordinary spelling.
    return s.toLowerCase().replace(/ς/g, "σ").replace(/ſ/g, "s").replace(/µ/g, "μ");
  }

  // Truncate by grapheme cluster, not UTF-16 code unit or code point:
  // slice(0, n) can cut an astral character in half, leaving a lone
  // surrogate that renders as U+FFFD, and spreading by code point still
  // cuts a flag (two regional indicators), a ZWJ emoji sequence, or a
  // base letter from its combining mark, leaving a dangling half. Cut
  // between clusters so every kept unit is whole.
  function truncateCodePoints(s, n) {
    if ([...s].length <= n) {
      return s;
    }
    var out = "";
    var count = 0;
    var segmenter =
      typeof Intl !== "undefined" && Intl.Segmenter
        ? new Intl.Segmenter(undefined, { granularity: "grapheme" })
        : null;
    if (segmenter) {
      for (var seg of segmenter.segment(s)) {
        if (count >= n) {
          break;
        }
        // Multi-code-point clusters (flags, ZWJ sequences, combining
        // sequences) count once: the Go Clip this mirrors counts code
        // points of a kept cluster whole or not at all.
        out += seg.segment;
        count += [...seg.segment].length;
        if (count > n) {
          out = out.slice(0, out.length - seg.segment.length);
          break;
        }
      }
      return out;
    }
    // No Segmenter (older browser): code points, halves of a pair
    // together, which is still better than a lone surrogate.
    var points = [...s];
    return points.slice(0, n).join("");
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

  function apiFetch(path, options) {
    return fetch(path, options).then((res) =>
      res.json().then(
        (body) => {
          if (!body || typeof body.code !== "number") {
            if (!res.ok) {
              throw new Error(`Request failed (${res.status})`);
            }
            return body;
          }
          if (body.code !== 0) {
            var err = new Error(body.msg || `Request failed (${res.status})`);
            err.code = body.code;
            err.status = res.status;
            err.data = body.data;
            throw err;
          }
          return body.data;
        },
        () => {
          throw new Error(`Request failed (${res.status})`);
        },
      ),
    );
  }

  function apiGet(path) {
    return apiFetch(path, { method: "GET" });
  }

  function apiPost(path, payload, headers) {
    return apiFetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", ...(headers || {}) },
      body: JSON.stringify(payload),
    });
  }

  function clampJobs(n) {
    var v = Number.isNaN(n) ? 1 : n;
    if (v < 1) {
      v = 1;
    }
    if (currentCpus > 0 && v > currentCpus) {
      v = currentCpus;
    }
    return v;
  }

  function clientBlockedText() {
    if (live?.running) {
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
    dryRunBtnEl.disabled = !!text || launchBusy || dryRunBusy || !configLoaded;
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
      } catch {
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
      // Full-string Number, not parseFloat: parseFloat("80abc") is 80 and
      // parseFloat("1e400") is Infinity, which JSON serializes as null and
      // the server then refuses with an unexplained 400. An empty or
      // non-numeric field is no limit (0), as before; a negative or
      // over-100 value passes through for the server's flag parser to
      // name, matching --usage-limit's 0..100 range. Locale decimal comma
      // is not converted: the field is type=number, so its value is the
      // invariant spelling.
      usageLimit: usageLimitValue(),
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
      parts.push(`branch ${infoBranch}`);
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
    } catch {
      return;
    }
    apiPost("/api/v1/runs/argv", { state: state }).then(
      (data) => {
        if (seq !== previewSeq) {
          return;
        }
        var argv = data?.argv || [];
        lastPreviewArgv = argv;
        renderBranchCommands();
        argvPreviewEl.textContent = `gauntlet ${argv.join(" ")}`;
        // The preview truncates with an ellipsis; the full command is the
        // one thing a reader copies to replay, so it stays reachable
        // whole on hover and to the copy button beside it.
        argvPreviewEl.title = argvPreviewEl.textContent;
        serverBlocked = data?.blocked || "";
        // The answer is about the directory in the field; the header is about
        // the one last loaded. Only when they are the same does it apply.
        if (data && typeof data.dirty === "boolean" && state.dir === currentConfigDir) {
          currentDirty = data.dirty;
          renderConfigInfo();
        }
        renderBlocked();
      },
      (err) => {
        if (seq !== previewSeq) {
          return;
        }
        argvPreviewEl.textContent = "gauntlet ";
        argvPreviewEl.title = argvPreviewEl.textContent;
        serverBlocked = err?.message ? err.message : "Command preview failed.";
        renderBlocked();
      },
    );
  }

  function loadMeta() {
    return apiGet("/api/v1/meta").then(
      (data) => {
        if (data?.version) {
          metaVersionEl.textContent = String(data.version);
        } else {
          metaVersionEl.textContent = "n/a";
        }
        if (data?.protocol_version) {
          protocolVersionEl.textContent = `protocol ${String(data.protocol_version)}`;
          protocolVersionEl.hidden = false;
        } else {
          protocolVersionEl.textContent = "";
          protocolVersionEl.hidden = true;
        }
        if (data?.dir && !dirInputEl.value.trim()) {
          dirInputEl.value = String(data.dir);
        }
      },
      (err) => {
        metaVersionEl.textContent = "n/a";
        showError(`Could not load server info: ${err?.message ? err.message : "request failed"}`);
      },
    );
  }

  function loadConfig() {
    var dir = dirInputEl.value.trim();
    var qs = dir ? `?dir=${encodeURIComponent(dir)}` : "";
    configFailed = false;
    renderBlocked();
    disableKeepingFocus(reloadConfigEl, errorTextEl);
    reloadConfigEl.textContent = "Loading...";
    if (reviewsLoadingEl) {
      reviewsLoadingEl.hidden = false;
      reviewsLoadingEl.textContent = "Loading reviews…";
    }
    return apiGet(`/api/v1/config${qs}`)
      .then(
        (data) => {
          applyConfig(data || {});
          hideError();
        },
        (err) => {
          configFailed = true;
          if (reviewsLoadingEl) {
            reviewsLoadingEl.textContent =
              "Could not load reviews. Fix the directory above and choose Reload config.";
          }
          showError(`Could not load configuration: ${err?.message || "request failed"}`);
        },
      )
      .then(() => {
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
    return `'${s.replace(/'/g, "'\\''")}'`;
  }

  function branchWorktreePath(dir, branch) {
    var slug = String(branch).replace(/[^A-Za-z0-9._-]+/g, "-");
    return `${String(dir).replace(/\/+$/, "")}-web-${slug}`;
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
      ? `Current checkout (${currentBranch})`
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
    if (cfg.defaults?.timeout) {
      timeoutEl.placeholder = String(cfg.defaults.timeout);
    }
    if (cfg.defaults?.suggestTimeout) {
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
      jobsHintEl.textContent = `Maximum ${fmtCount(currentCpus)} (CPUs).`;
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
    fileSignalName = cfg.suggest?.fileSignalName ? String(cfg.suggest.fileSignalName) : "gauntlet";
    addOption(fileSignalName, fileSignalName);
    var labels = cfg.suggest?.agents || [];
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
  // fallback and records its tool; upgradeMarks swaps the vendor SVG in
  // when the table arrives, and a failed logos.js leaves the fallback —
  // the mark is decoration beside the agent's name either way.
  var markWraps = [];
  function agentMark(label) {
    var tool = String(label || "")
      .split(":")[0]
      .split("@")[0];
    var wrap = document.createElement("span");
    wrap.className = "agent-ic";
    wrap.appendChild(logoSvg(tool) || fallbackMarkSvg());
    markWraps.push({ tool: tool, el: wrap });
    return { el: wrap, svg: wrap.firstChild };
  }
  function logoSvg(tool) {
    var logos = window.LOGO_SVG || {};
    if (!Object.hasOwn(logos, tool)) {
      return null;
    }
    var text = String(logos[tool]).split("lobe-icons-").join(`m${++markSeq}-`);
    var root = new DOMParser().parseFromString(text, "image/svg+xml").documentElement;
    if (root?.nodeName !== "svg") {
      return null;
    }
    var svg = document.importNode(root, true);
    svg.setAttribute("aria-hidden", "true");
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
    for (var i = 0; i < markWraps.length; i++) {
      var m = markWraps[i];
      if (!m.el.isConnected) {
        continue;
      }
      var svg = logoSvg(m.tool);
      if (svg) {
        m.el.replaceChildren(svg);
      }
    }
  }

  // A count is reported, not performed: it takes the value the run
  // reported, at once, so a polling tick never shows a number the run
  // never had. The meter bar likewise takes its share directly; both were
  // rolls and springs settling onto a reading that was already known.
  function countTo(el, target, fmt) {
    el.textContent = fmt(target);
  }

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
      includeEl.setAttribute("aria-label", `Include agent ${shown}`);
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
      var hasTemplate = !!agent.argvTemplate?.length;
      if (hasTemplate || agent.custom) {
        var templateEl = document.createElement("code");
        templateEl.className = "a-template";
        templateEl.textContent = `Argv template: ${hasTemplate ? agent.argvTemplate.join(" ") : "n/a"}`;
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
        : (shown === total ? "" : `Showing ${fmtCount(shown)} of ${fmtCount(total)}. `) +
            fmtCount(on) +
            " of " +
            fmtCount(total) +
            " selected.",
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
    if (!reviewsEmptyEl.hidden && reviewsEmptyTextEl) {
      // Name which narrowing hid every row, and give the way out on the
      // same line: clearing the search alone still hides rows a set chip
      // holds back, so the recovery clears both.
      var emptWhy = [];
      if (rawQuery) {
        emptWhy.push(`search “${reviewFilterEl.value.trim()}”`);
      }
      if (activeSet) {
        emptWhy.push(`set “${activeSet}”`);
      }
      reviewsEmptyTextEl.textContent = `No review matches${emptWhy.length ? ` (${emptWhy.join(" and ")})` : ""}.`;
      reviewsClearFilterEl.hidden = !(rawQuery || activeSet);
    }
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
      reviewEntries[i].rowEl.removeAttribute("aria-current");
      reviewEntries[i].nameEl.removeAttribute("aria-current");
    }
    syncDetail();
  }

  function selectReview(entry) {
    selectedEntry = entry;
    for (var i = 0; i < reviewEntries.length; i++) {
      var isSelected = reviewEntries[i] === entry;
      reviewEntries[i].rowEl.classList.toggle("selected", isSelected);
      // The selected row was carried by the inset bar and background
      // alone: a screen reader heard a row that looked chosen with no
      // chosen state (SC 4.1.2, 1.4.1). Expose it on the row and on its
      // name button, the control that moves focus into the detail.
      if (isSelected) {
        reviewEntries[i].rowEl.setAttribute("aria-current", "true");
        reviewEntries[i].nameEl.setAttribute("aria-current", "true");
      } else {
        reviewEntries[i].rowEl.removeAttribute("aria-current");
        reviewEntries[i].nameEl.removeAttribute("aria-current");
      }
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
    // The visible count is visual context; name the total so a screen
    // reader hears "Acme, 12 reviews" through the pressed state (4.1.2).
    btn.setAttribute("aria-label", `${label}, ${fmtCount(count)} reviews`);
    var n = document.createElement("span");
    n.className = "n";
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
        if (!Object.hasOwn(byName, name)) {
          byName[name] = { review: reviews[ri], groups: [] };
          reviewEntries.push(byName[name]);
        }
        byName[name].groups.push(groupName);
      }
    }
    // Locale-aware collation, as the CLI lists get from root collation:
    // byte order puts "Zebra" before "apple" and every accented or
    // non-Latin name after every ASCII one, and never returns 0, so two
    // spellings of one name order arbitrarily. localeCompare has no
    // locale argument here: the browser's own, next to the digits.
    reviewEntries.sort((a, b) => String(a.review.name).localeCompare(String(b.review.name)));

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
      toggleEl.setAttribute("aria-label", `Include review ${reviewName}`);
      toggleEl.checked =
        hasLoadedReviews && Object.hasOwn(previousSelection, reviewName)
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

      // The summary is a real button, not a span with a click handler:
      // the row's click area already opened the detail for a pointer, but
      // a span gave a keyboard reader no way in from the text they were
      // reading (SC 2.1.1). A native button carries Enter/Space, focus,
      // and its name for free; the click opens the detail the row click
      // does. The visible text stays pure — wrapping it in when it is
      // truncated would clip the ellipsis line the grid budgets for —
      // and the accessible name names the action and the full summary
      // (SC 4.1.2), which is also the full text, no hover required
      // (SC 1.4.13).
      var summaryEl = document.createElement("button");
      summaryEl.type = "button";
      summaryEl.className = "r-sum";
      summaryEl.textContent = review.summary ? String(review.summary) : "n/a";
      summaryEl.title = summaryEl.textContent;
      summaryEl.setAttribute(
        "aria-label",
        `Show details for ${reviewName}: ${summaryEl.textContent}`,
      );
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
      entry.summaryEl = summaryEl;
      entry.searchFold = fold(haystack);
      entry.phraseFolds = (review.phrases || []).map((ph) => fold(String(ph)));

      rowEl.addEventListener(
        "click",
        ((en) => (ev) => {
          if (ev.target === en.toggleEl) {
            return;
          }
          selectReview(en);
          // The detail sits after the whole list in tab order; the name
          // button takes the reader there, and Close brings them back.
          // The summary is the same door: it moves focus to the detail
          // heading too, so a pointer click on the summary lands the
          // keyboard reader where the name button would have.
          if (ev.target === en.nameEl || ev.target === en.summaryEl) {
            detailNameEl.focus();
          }
        })(entry),
      );

      reviewGroupsEl.appendChild(rowEl);
    }

    hasLoadedReviews = true;
    if (rememberedName && Object.hasOwn(byName, rememberedName)) {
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
            (on === total ? `all ${fmtCount(total)}` : `${fmtCount(on)} of ${fmtCount(total)}`) +
            " reviews",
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

  function renderSummary() {
    var s = summaryParts();
    var lead = sentenceCase(s.reviews);
    var text = `${lead}, shared across ${s.agents}, ${s.pace}. ${s.changes}`;
    // aria-live: rebuild only when the sentence changes, or every live
    // event re-announces it.
    if (runSummaryEl.textContent === text + s.unsafe.map((u) => ` ${u}`).join("")) {
      renderRail();
      return;
    }
    runSummaryEl.textContent = text;
    for (var i = 0; i < s.unsafe.length; i++) {
      var bad = document.createElement("span");
      bad.className = "bad";
      bad.textContent = ` ${s.unsafe[i]}`;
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
    confirmRow("Reviews", `${sentenceCase(s.reviews)}.`);
    confirmRow("Agents", `${sentenceCase(s.agents)}, ${s.pace}.`);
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
    openDialog(confirmDialogEl, launchBtnEl);
    confirmCancelEl.focus();
  }

  function showResult(title, text) {
    resultTitleEl.textContent = title;
    resultOutputEl.textContent = text;
    if (!resultPanelEl.open) {
      openDialog(resultPanelEl, launchBtnEl.disabled ? dryRunBtnEl : launchBtnEl);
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
    params.set("name", String(selectedEntry.review.name || ""));
    params.set("dir", state.dir || "");
    params.set("prompt_dir", state.promptDir || "");
    params.set("timeout", state.timeout || "");
    params.set("yolo", state.yolo ? "1" : "0");
    params.set("paths", (state.paths || []).join(","));
    params.set("append", state.append || "");
    disableKeepingFocus(promptPreviewBtnEl, promptStatusEl);
    promptStatusEl.textContent = "Loading prompt...";
    apiGet(`/api/v1/config/prompt?${params.toString()}`)
      .then(
        (data) => {
          if (selectedEntry !== entry) {
            return;
          }
          var prompt = data?.prompt ? String(data.prompt) : "";
          promptOutputEl.textContent = prompt;
          promptOutputEl.hidden = !prompt;
          promptCopyBtnEl.disabled = !prompt;
          promptStatusEl.textContent = prompt ? "" : "No prompt returned.";
        },
        (err) => {
          if (selectedEntry !== entry) {
            return;
          }
          promptOutputEl.textContent = "";
          promptOutputEl.hidden = true;
          promptCopyBtnEl.disabled = true;
          promptStatusEl.textContent = `Could not load prompt: ${err?.message ? err.message : "request failed"}`;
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
        () => {
          done(true);
        },
        () => {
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
    copyText(text, (ok) => {
      promptStatusEl.textContent = ok
        ? "Prompt copied."
        : "Copy failed - select the prompt text and copy it manually.";
    });
  }

  function previewSuggestions() {
    var state = collectState();
    disableKeepingFocus(suggestPreviewBtnEl, suggestStatusEl);
    suggestStatusEl.textContent = "Loading suggestions...";
    apiPost("/api/v1/config/suggest-preview", {
      dir: state.dir,
      prompt_dir: state.promptDir,
      exclude: state.exclude || [],
    })
      .then(
        (data) => {
          var suggestions = data?.suggestions || [];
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
            includeEl.setAttribute("aria-label", `Include ${name}`);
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
                : fmtCount(suggestion.weight));
            li.appendChild(weightEl);
            suggestListEl.appendChild(li);
          }
          suggestResultsEl.hidden = false;
          suggestApplyBtnEl.disabled = suggestions.length === 0;
          suggestStatusEl.textContent = suggestions.length
            ? ""
            : data?.error
              ? `No suggestions returned: ${truncateCodePoints(String(data.error), 300)}`
              : "No suggestions for this directory. The file-signal suggester reads project files — point the directory at a repository, then Reload config.";
        },
        (err) => {
          pendingSuggestions = [];
          suggestResultsEl.hidden = true;
          suggestApplyBtnEl.disabled = true;
          suggestStatusEl.textContent = `Could not preview suggestions: ${err?.message || "request failed"}`;
        },
      )
      .then(() => {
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
      (pluralCategory(matched) === "one" ? " suggested review" : " suggested reviews") +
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
      startedAtMono: 0,
      endedAtMono: 0,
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

  // Elapsed spans are measured on the monotonic clock, never Date.now():
  // a wall-clock step (NTP correction, manual change, laptop sleep across a
  // DST transition with a changed offset) would jump a lane's running time
  // by the step, or freeze it backwards, while the run itself took the
  // monotonic span. performance.now() has no epoch and no zone, which is
  // all an elapsed reading needs. Date.now() stays only where a wall
  // instant is the value itself (the launch idempotency fallback wants
  // uniqueness); every measured span, including the token-rate windows,
  // runs on this clock at arrival.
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

  function liveLaneKey(ev) {
    return `${ev.agent || ""}|${ev.dir || ""}`;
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
    feedRenderTimer = setTimeout(() => {
      feedRenderTimer = null;
      renderLiveFeed();
    }, 120);
  }

  // The feed rows already built, keyed by feed index, so a render appends
  // only the new lines instead of rebuilding the whole list: rebuilding
  // destroys any row a reader's focus or selection sits on and forces a
  // screen reader to re-announce or drop its place (WCAG 2.4.3, 4.1.3).
  var liveFeedRows = new Map();
  var liveFeedKey = "";

  function liveFeedMatches(line) {
    if (live.worker && line.lane !== live.worker) {
      return false;
    }
    if (live.feedFilter === "err" && line.kind !== "Error" && line.kind !== "Result") {
      return false;
    }
    return true;
  }

  function renderLiveFeed() {
    if (!live || live.feedPaused) {
      return;
    }
    // The feed is Run-panel list chrome: painting up to 300 rows
    // (every 120ms while a run streams) behind Configure paints
    // nothing anyone can see. State alone drives the next visible
    // render, which renderSection supplies on entry to Run — the
    // same skip renderLiveReviews already takes. Rows keep their
    // nodes across a hidden stretch, so focus/selection survives it.
    if (currentSection !== "live") {
      return;
    }
    // A changed filter or worker, or a reset feed, is a new list: rebuild
    // it. An ordinary render only appends.
    var key = `${String(live.feedFilter)}|${String(live.worker || 0)}`;
    var atBottom = liveFeedEl.scrollHeight - liveFeedEl.scrollTop - liveFeedEl.clientHeight < 48;
    var shown = 0;
    if (key !== liveFeedKey) {
      liveFeedEl.textContent = "";
      liveFeedRows.clear();
      liveFeedKey = key;
    }
    for (var i = 0; i < live.feed.length; i++) {
      var line = live.feed[i];
      if (!liveFeedMatches(line)) {
        continue;
      }
      shown++;
      var li = liveFeedRows.get(i);
      if (!li) {
        li = document.createElement("li");
        li.setAttribute("data-k", line.kind);
        var who = document.createElement("span");
        who.className = "who";
        var txt = document.createElement("span");
        txt.className = "txt";
        li.appendChild(who);
        li.appendChild(txt);
        liveFeedRows.set(i, li);
        liveFeedEl.appendChild(li);
      }
      // The same index with new text (a repeated line folds into its
      // count) updates in place; untouched rows keep their nodes, so a
      // reader browsing them keeps their place.
      var whoEl = li.firstChild;
      var txtEl = li.lastChild;
      if (whoEl.textContent !== (line.review || "")) {
        whoEl.textContent = line.review || "";
      }
      // The "!" says error without relying on the colour.
      var txtText =
        (line.kind === "Error" ? "! " : "") +
        line.text +
        (line.repeat > 1 ? ` (x${fmtCount(line.repeat)})` : "");
      if (txtEl.textContent !== txtText) {
        txtEl.textContent = txtText;
      }
      li.setAttribute("data-k", line.kind);
    }
    // Rows past the retained window (the feed is spliced from the front,
    // shifting every index) no longer name their line: rebuild against
    // the shifted indexes rather than paint one line under another's row.
    var stale = liveFeedRows.size > 0 && live.feed.length > 0 && !liveFeedRows.has(0);
    if (stale) {
      liveFeedEl.textContent = "";
      liveFeedRows.clear();
      liveFeedKey = key;
      for (var j = 0; j < live.feed.length; j++) {
        var line2 = live.feed[j];
        if (!liveFeedMatches(line2)) {
          continue;
        }
        var li2 = document.createElement("li");
        li2.setAttribute("data-k", line2.kind);
        var who2 = document.createElement("span");
        who2.className = "who";
        who2.textContent = line2.review || "";
        var txt2 = document.createElement("span");
        txt2.className = "txt";
        txt2.textContent =
          (line2.kind === "Error" ? "! " : "") +
          line2.text +
          (line2.repeat > 1 ? ` (x${fmtCount(line2.repeat)})` : "");
        li2.appendChild(who2);
        li2.appendChild(txt2);
        liveFeedRows.set(j, li2);
        liveFeedEl.appendChild(li2);
      }
    }
    // A narrowed feed that matches nothing is blank under a heading that
    // promises lines: name the narrowing and the way back, as the Reviews
    // empty state does, instead of leaving the reader to guess whether
    // agents are quiet or the filter hid every line.
    if (shown === 0 && live.feed.length > 0) {
      liveFeedEmptyEl.textContent = live.worker
        ? "No lines from this worker yet. Show all workers to see every line."
        : "No results or errors yet. Show All to see every line.";
      liveFeedEmptyEl.hidden = false;
    } else if (shown === 0) {
      liveFeedEmptyEl.textContent = live.running
        ? "No agent output yet."
        : "No agent output this run.";
      liveFeedEmptyEl.hidden = false;
    } else {
      liveFeedEmptyEl.hidden = true;
    }
    // Follow the tail only when the reader was already at it: yanking the
    // scroll position on every render (every 120ms while a run streams)
    // makes earlier lines unreadable (WCAG 2.2.2).
    if (atBottom || liveFeedEl.scrollTop === 0) {
      liveFeedEl.scrollTop = liveFeedEl.scrollHeight;
    }
  }

  function scheduleLiveRender() {
    if (!live || live.renderTimer) {
      return;
    }
    live.renderTimer = setTimeout(() => {
      live.renderTimer = null;
      renderLiveAgents();
      renderLiveReviews();
      renderLive();
    }, 150);
  }

  function applyLiveEvent(ev) {
    if (!ev?.ev) {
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
    // startedAt is the run's wall instant from the server event (presence
    // only: whether a run exists and has ended). The elapsed clock runs on
    // startedAtMono, the local monotonic reading at first sight, so a
    // server/client clock step between the two clocks cannot stretch it.
    if (!L.startedAt && ev.ts) {
      var parsed = Date.parse(ev.ts);
      if (!Number.isNaN(parsed)) {
        L.startedAt = parsed;
        if (!L.startedAtMono) {
          L.startedAtMono = monoNow();
        }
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
        ls.start = monoNow();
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
        // The rate window is measured on this page's monotonic clock at
        // arrival, not on the server's wall stamp (ev.ts): the two clocks
        // step independently, so an NTP correction or a DST offset shift
        // on either host would stretch or rewind the denominator (and a
        // replayed journal's stamps compress it to nothing). Arrival
        // time is the span the tokens actually accrued over as seen here.
        var t = monoNow();
        if (lu.lastAt && t - lu.lastAt >= 500) {
          // Only growth over the window is a rate: a smaller cumulative
          // report (retry reset, replay) would round to a negative rate
          // the cell reads as unmeasured anyway (rate > 0), yet it would
          // stand as lu.rate until a later window overwrites it, and a
          // non-finite delta (Infinity tokens) likewise. Keep the last
          // measured rate, as the terminal lane does. Mirrors Ui sampleRate.
          var delta = lu.liveTokens - lu.lastTokens;
          if (delta > 0 && Number.isFinite(delta)) {
            lu.rate = Math.round(delta / ((t - lu.lastAt) / 1000));
          } else if (!Number.isFinite(lu.rate) || lu.rate < 0) {
            lu.rate = 0;
          }
        }
        lu.lastTokens = lu.liveTokens;
        lu.lastAt = t;
        break;
      }
      case "review_end": {
        var lr = liveLane(ev);
        lr.review = "";
        // An empty status is publication metadata, not an outcome: the Go
        // tallies skip it, so it must not count, grow runs, or mark the review.
        var statusKey = ev.status || "";
        if (statusKey) {
          lr.done++;
        }
        lr.tokens += ev.tokens || 0;
        lr.liveTokens = 0;
        lr.rate = 0;
        if (liveFailed(ev.status)) {
          lr.failed++;
        }
        if (statusKey) {
          L.counts[statusKey] = (L.counts[statusKey] || 0) + 1;
        }
        L.tokens += ev.tokens || 0;
        if (statusKey) {
          liveMarkReview(ev.review, statusKey, ev.agent);
        }
        if (statusKey && live.reviews[ev.review]) {
          live.reviews[ev.review].runs++;
        }
        break;
      }
      case "merge":
        if (ev.status === "conflict") {
          pushLiveFeed({
            lane: ev.lane,
            text: `${ev.review || ""} (${ev.branch || ""}) unmerged`,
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
        label += ` @${base}`;
      }
    }
    return label;
  }

  function setText(el, text) {
    if (el.textContent !== text) {
      el.textContent = text;
    }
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
    lane.ui = ui;
    return ui;
  }

  function renderLiveAgents() {
    if (!live) {
      return;
    }
    // Lane rows are Run-panel chrome too (ticked every second):
    // behind Configure they paint nothing, and state alone drives
    // the visible repaint renderSection makes on entry to Run.
    // The first build is exempt — it creates the lane.ui records
    // that repaint updates — so the skip needs an existing row.
    if (currentSection !== "live" && live.laneOrd.length > 0 && live.lanes[live.laneOrd[0]]?.ui) {
      return;
    }
    for (var i = 0; i < live.laneOrd.length; i++) {
      var lane = live.lanes[live.laneOrd[i]];
      var ui = laneRow(lane);
      var work = lane.review
        ? lane.review + (lane.attempt > 1 ? ` ↻${fmtCount(lane.attempt)}` : "")
        : "—";
      setText(ui.label, laneDisplay(lane));
      setText(ui.cells[1], work);
      ui.cells[1].title = work;
      setText(ui.cells[2], lane.review && lane.start ? fmtElapsed(monoNow() - lane.start) : "—");
      setText(ui.cells[3], fmtCount(lane.done));
      setText(ui.cells[4], fmtCount(lane.failed));
      ui.cells[4].classList.toggle("bad", lane.failed > 0);
      setText(ui.cells[5], fmtTokens(lane.tokens + lane.liveTokens));
      setText(ui.cells[6], lane.rate > 0 ? fmtCount(lane.rate) : "n/a");
      ui.tr.classList.toggle("idle", !lane.review);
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
      n.setAttribute("aria-hidden", "true");
      btn.appendChild(n);
      btn.addEventListener(
        "click",
        ((key) => () => {
          if (!live) {
            return;
          }
          live.tab = key;
          renderLiveReviews();
        })(LIVE_TABS[i][0]),
      );
      liveTabsEl.appendChild(btn);
      liveTabButtons[LIVE_TABS[i][0]] = { el: btn, n: n };
    }
  }

  // Rows already built, keyed by review name, as the feed keeps its
  // rows: a render every 150ms while a run streams updates each shown
  // row in place instead of destroying and recreating every node, so
  // focus or selection on a row survives and no layout pass reflows a
  // fresh list. A row hidden by the tab filter leaves the DOM but
  // keeps its nodes for when its tab shows it again; resetLiveUi
  // clears the cache with the list it empties.
  var liveReviewRows = new Map();

  function renderLiveReviews() {
    if (!live) {
      return;
    }
    // Spending a render while the Run panel is hidden behind
    // Configure paints nothing anyone can see. State alone drives the
    // next visible render, so skipping here loses no update.
    if (currentSection !== "live") {
      return;
    }
    var tally = { all: 0, running: 0, failed: 0, ok: 0 };
    var shown = 0;
    var wanted = new Set();
    for (var r = 0; r < live.reviewOrd.length; r++) {
      var name = live.reviewOrd[r];
      var rev = live.reviews[name];
      var bucket = liveBucket(rev.status);
      tally.all++;
      if (Object.hasOwn(tally, bucket)) {
        tally[bucket]++;
      }
      if (live.tab !== "all" && live.tab !== bucket) {
        continue;
      }
      wanted.add(name);
      var row = liveReviewRows.get(name);
      if (!row) {
        var li = document.createElement("li");
        var st = document.createElement("span");
        st.className = "st";
        var nm = document.createElement("span");
        nm.className = "nm";
        nm.title = name;
        var by = document.createElement("span");
        by.className = "by";
        li.appendChild(st);
        li.appendChild(nm);
        li.appendChild(by);
        row = { li: li, st: st, nm: nm, by: by };
        liveReviewRows.set(name, row);
      }
      row.li.setAttribute("data-s", rev.status || "");
      row.li.className = bucket === "failed" ? "bad" : "";
      setText(
        row.st,
        Object.hasOwn(STATUS_TEXT, rev.status) ? STATUS_TEXT[rev.status] : rev.status || "n/a",
      );
      setText(row.nm, name);
      var byText = (rev.agent || "") + (rev.runs > 1 ? ` ×${fmtCount(rev.runs)}` : "");
      setText(row.by, byText);
      row.by.title = byText;
      // Append in review order: appending an already-connected row
      // moves it, so the list stays in reviewOrd order across renders
      // and tab switches without rebuilding any node.
      liveReviewListEl.appendChild(row.li);
      shown++;
    }
    // Rows the tab now hides leave the DOM here; their nodes stay
    // cached above for the tab that shows them again. Dropping the
    // hidden rows keeps the visible list exactly the shown set.
    var wantedNodes = new Set();
    for (var wName of wanted) {
      wantedNodes.add(liveReviewRows.get(wName).li);
    }
    for (var child of Array.from(liveReviewListEl.children)) {
      if (!wantedNodes.has(child)) {
        child.remove();
      }
    }
    // A tab that matches nothing leaves the list blank under a heading that
    // says the run has reviews: name the tab and the way back to All on the
    // same line, the way the Configure empty state names its filter.
    if (tally.all > 0 && shown === 0) {
      var activeTab = liveTabButtons[live.tab];
      var tabName = activeTab ? activeTab.el.childNodes[0].textContent : live.tab;
      liveReviewEmptyEl.textContent = `No ${tabName.toLocaleLowerCase()} reviews. Show All to see every review.`;
      liveReviewEmptyEl.hidden = false;
    } else if (tally.all === 0 && live.running) {
      liveReviewEmptyEl.textContent = "No reviews have started yet.";
      liveReviewEmptyEl.hidden = false;
    } else {
      liveReviewEmptyEl.hidden = true;
    }
    for (var key in liveTabButtons) {
      liveTabButtons[key].n.textContent = fmtCount(tally[key]);
      // Name the tally: the visible count alone reads as a bare number
      // after the label, with no unit (WCAG 4.1.2).
      liveTabButtons[key].el.setAttribute(
        "aria-label",
        `${liveTabButtons[key].el.childNodes[0].textContent}, ${fmtCount(tally[key])} reviews`,
      );
      liveTabButtons[key].el.setAttribute("aria-pressed", live.tab === key ? "true" : "false");
      liveTabButtons[key].el.classList.toggle("bad", key === "failed" && tally.failed > 0);
    }
  }

  function renderLiveElapsed() {
    if (!live?.startedAtMono) {
      liveElapsedEl.textContent = "";
      return;
    }
    // The clock stops with the run; the tick keeps firing after it.
    if (!live.running && live.endedAtMono) {
      liveElapsedEl.textContent = fmtElapsed(live.endedAtMono - live.startedAtMono);
      return;
    }
    liveElapsedEl.textContent = fmtElapsed(monoNow() - live.startedAtMono);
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
    liveReviewRows.clear();
    liveFeedEl.textContent = "";
    liveFeedRows.clear();
    liveFeedKey = "";
    liveFeedEmptyEl.hidden = true;
    setMeter(0, 0);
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
      if (!L.endedAtMono) {
        L.endedAtMono = monoNow();
      }
      if (t.failed > 0) {
        state = `Finished with failures (exit ${L.lastCode})`;
        ds = "bad";
      } else if (L.lastCode !== 0) {
        state = `Ended early (exit ${L.lastCode})`;
        ds = "bad";
      } else {
        state = "Finished";
        ds = "done";
      }
    }
    setText(liveStateEl, state);
    liveStateEl.setAttribute("data-state", ds);
    liveRunIdEl.textContent = L.runId ? `run ${L.runId}` : "";
    liveArgvEl.textContent = L.argv.length ? `gauntlet ${L.argv.join(" ")}` : "";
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
    livePauseBtnEl.setAttribute("aria-pressed", L.paused ? "true" : "false");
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
    // A finished run is the ordinary case for the same command again, the
    // same ask the dashboard makes with r/y: Back to Configure edits the
    // form, Run again relaunches it as-is. Navigating back first would
    // leave the obvious next action a tab click away with nothing on
    // screen saying so.
    var rerunVisible = !L.running && L.startedAt > 0;
    liveRerunBtnEl.hidden = !rerunVisible;
    liveRerunBtnEl.disabled = launchBusy || !!effectiveBlockedText();
    liveRerunBtnEl.title = liveRerunBtnEl.disabled
      ? "Fix the blocked reason in Configure, then run again."
      : "";
    if (controlFocused) {
      liveBackBtnEl.focus();
    }
    runBadgeEl.hidden = !L.running;

    var progress = t.of ? `${fmtCount(t.done)} of ${fmtCount(t.of)}` : fmtCount(t.done);
    liveTitleEl.textContent =
      progress +
      (pluralCategory(t.done) === "one" && !t.of ? " review finished" : " reviews finished");
    liveMeterEl.hidden = !t.of;
    if (t.of) {
      liveMeterEl.setAttribute("aria-valuemax", String(t.of));
      liveMeterEl.setAttribute("aria-valuenow", String(t.done));
      // Name/text value: bare numbers read as "5" with no unit (4.1.2).
      liveMeterEl.setAttribute(
        "aria-valuetext",
        `${fmtCount(t.done)} of ${fmtCount(t.of)} reviews finished, ${fmtCount(t.failed)} failed`,
      );
      setMeter((100 * (t.done - t.failed)) / t.of, (100 * t.failed) / t.of);
    }
    countTo(statDoneEl, t.done, fmtCount);
    countTo(statFailEl, t.failed, fmtCount);
    statFailEl.classList.toggle("bad", t.failed > 0);
    countTo(statRunEl, t.running, fmtCount);
    countTo(statTokEl, t.tokens, fmtTokens);
    var left = t.of - t.done - t.running;
    liveWaitingEl.textContent = L.running && left > 0 ? `${fmtCount(left)} not started yet.` : "";
    // The tab says how the run is going while the reader is elsewhere.
    document.title = `${hasRun ? `${(L.running ? `(${progress}) ` : "") + state} — ` : ""}gauntlet`;
    renderLiveElapsed();
    renderBlocked();
  }

  function connectLive() {
    var L = ensureLive();
    if (L.es) {
      return;
    }
    L.es = new EventSource("/api/v1/runs/current/events");
    L.es.onmessage = (msg) => {
      try {
        applyLiveEvent(JSON.parse(msg.data));
      } catch {
        /* ignore malformed frames */
      }
    };
    if (!L.pollTimer) {
      L.pollTimer = setInterval(() => {
        if (document.hidden) {
          return;
        }
        syncLiveState();
      }, 2000);
    }
    if (!L.tickTimer) {
      L.tickTimer = setInterval(() => {
        if (!live || document.hidden) {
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
    var choice = menuState && (menuState.menu.Actions || [])[action.selectedIndex];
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
      choice?.TargetPrompt ? `Target — ${choice.TargetPrompt}` : "Target",
    );
    value.setAttribute("aria-label", choice?.Prompt ? `Value — ${choice.Prompt}` : "Value");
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
    apiGet(`${controlPath}?${query}`)
      .then((data) => {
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
          rows.some((item, i) => item.ID !== row.options[i].value)
        ) {
          row.replaceChildren();
          rows.forEach((item) => {
            row.add(new Option(item.Summary, item.ID));
          });
          row.value = menu.Selected;
        } else {
          rows.forEach((item, i) => {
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
          actions.forEach((item) => {
            action.add(new Option(item.Label, item.Action));
          });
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

  panel.addEventListener("toggle", () => {
    refreshControls(true);
  });
  $("controlTabs")
    .querySelectorAll("button")
    .forEach((button) => {
      button.addEventListener("click", () => {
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
  $("controlSets").addEventListener("change", () => {
    row.replaceChildren();
    refreshControls(true);
  });
  row.addEventListener("change", () => {
    refreshControls(true);
  });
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
      sentRevision = revision,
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
      controlStatus.textContent =
        `${choice.Label}: press Apply again to confirm, or change the action to cancel.`;
      return;
    }
    confirming = null;
    apply.textContent = "Apply";
    apply.classList.remove("unsafe");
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
    var controlKey =
      window.crypto && crypto.randomUUID
        ? crypto.randomUUID()
        : `control-${Date.now()}-${Math.random().toString(36).slice(2)}`;
    apiPost(
      controlPath,
      { runId: state.runId, dir: state.dir, command: cmd },
      { "Idempotency-Key": controlKey },
    )
      .then((result) => {
        if (menuState !== state || sentRevision !== revision) {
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
        if (menuState === state && sentRevision === revision) {
          controlStatus.textContent = err.message;
        }
      })
      .finally(() => {
        sending = false;
        syncLiveState();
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
    if (d.argv?.length) {
      L.argv = d.argv;
    }
    if (d.lastCode !== null && d.lastCode !== undefined) {
      L.lastCode = d.lastCode;
    }
    renderLive();
  }

  function syncLiveState() {
    return apiGet("/api/v1/runs/current").then(
      (d) => {
        if (!d) {
          return;
        }
        var L = ensureLive();
        applyLiveMeta(d);
        refreshControls(false);
        if (d.running) {
          if (!L.startedAtMono) {
            L.startedAtMono = monoNow();
            L.startedAt = Date.now();
          }
          connectLive();
        }
      },
      () => {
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
    // startedAt (wall) marks presence for the finished-state branches; the
    // elapsed reading itself runs on startedAtMono.
    live.startedAt = Date.now();
    live.startedAtMono = monoNow();
    // A new run starts with no transient note: the previous run's
    // "Stopping…" or "Finishing…" outlived its state object otherwise.
    liveStatusEl.textContent = "";
    // The new state shows every line, live: the feed buttons say so too.
    liveFeedPauseBtnEl.textContent = "Pause feed";
    liveFeedPauseBtnEl.setAttribute("aria-pressed", "false");
    setLiveFeedFilter("all");
    renderLive();
    connectLive();
  }

  function liveControl(action) {
    // Pause and Resume are the only live controls with no immediate note:
    // Finish and Stop say "Finishing…" / "Stopping…" before the POST
    // returns, Pause said nothing until the server replied, so a slow
    // round trip read as a dead click and invited a second press that
    // would resume a run the reader meant to pause.
    var pendingNote = "";
    if (action === "pause") {
      pendingNote = "Pausing…";
    } else if (action === "resume") {
      pendingNote = "Resuming…";
    }
    if (pendingNote) {
      liveStatusEl.textContent = pendingNote;
    }
    // One key per click: a retried POST (lost response, proxy retry)
    // replays the first application instead of toggling a second time.
    var controlKey =
      window.crypto && crypto.randomUUID
        ? crypto.randomUUID()
        : String(Date.now()) + "-" + Math.random();
    return apiPost(`/api/v1/runs/current/${action}`, {}, { "Idempotency-Key": controlKey }).then(
      (d) => {
        if (pendingNote && liveStatusEl.textContent === pendingNote) {
          liveStatusEl.textContent = "";
        }
        applyLiveMeta(d);
        refreshControls(false);
        renderLiveAgents();
        renderLiveReviews();
      },
      (err) => {
        liveStatusEl.textContent = err?.message ? err.message : "Control failed.";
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
    // One key per Start click: a retry of this POST after a lost response
    // replays the server's acceptance instead of starting the run twice.
    // A fresh click (launchBusy cleared) mints a new key.
    var launchKey =
      window.crypto && crypto.randomUUID
        ? crypto.randomUUID()
        : `launch-${Date.now()}-${Math.random().toString(36).slice(2)}`;
    apiFetch("/api/v1/runs", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Idempotency-Key": launchKey,
      },
      body: JSON.stringify({ state: collectState() }),
    })
      .then(
        (data) => {
          resetLiveForLaunch(data?.argv || []);
          switchSection("live", true);
          footerStatusEl.textContent = "Run started.";
        },
        (err) => {
          showResult(
            "The run did not start",
            err?.message ? err.message : "The server refused the run.",
          );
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
          var output = data?.output ? String(data.output) : "";
          var argv = data?.argv || [];
          showResult("Dry run", output || `gauntlet ${argv.join(" ")}`);
          footerStatusEl.textContent = "Dry run complete.";
        },
        (err) => {
          showResult("Dry run failed", err?.message ? err.message : "Dry run failed.");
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
    // Returning to Run repaints from state: renders that fired while
    // it was hidden were skipped (renderLiveReviews, renderLiveFeed,
    // renderLiveAgents).
    if (name === "live" && live) {
      renderLiveReviews();
      renderLiveFeed();
      renderLiveAgents();
    }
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

  window.addEventListener("hashchange", () => {
    renderSection(sectionFromHash());
  });

  // Any state change refreshes the argv preview, debounced. The filter box
  // is view-local and the directory applies on Reload, so neither schedules.
  document.addEventListener("input", (ev) => {
    if (ev.target === reviewFilterEl) {
      applyFilter();
      return;
    }
    if (ev.target === dirInputEl) {
      return;
    }
    scheduleArgvPreview();
  });
  document.addEventListener("change", (ev) => {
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
    syncSwitches();
    scheduleArgvPreview();
  });

  dirFormEl.addEventListener("submit", (ev) => {
    ev.preventDefault();
    loadConfig();
  });
  errorDismissEl.addEventListener("click", hideError);

  var navButtons = document.querySelectorAll("[data-section]");
  for (var nb = 0; nb < navButtons.length; nb++) {
    navButtons[nb].addEventListener(
      "click",
      ((btn) => () => {
        switchSection(btn.getAttribute("data-section"), true);
      })(navButtons[nb]),
    );
  }
  var modeButtons = document.querySelectorAll("[data-mode-btn]");
  for (var mb = 0; mb < modeButtons.length; mb++) {
    modeButtons[mb].addEventListener(
      "click",
      ((btn) => () => {
        switchSection(
          btn.getAttribute("data-mode-btn") === "run" ? "live" : lastConfigSection,
          true,
        );
      })(modeButtons[mb]),
    );
  }

  // A row's own checkbox, and the copy of it in the detail column.
  reviewGroupsEl.addEventListener("change", refreshReviews);
  detailIncludeEl.addEventListener("change", () => {
    if (!selectedEntry) {
      return;
    }
    selectedEntry.toggleEl.checked = detailIncludeEl.checked;
    syncSwitches(reviewDetailEl);
    refreshReviews();
  });
  detailCloseEl.addEventListener("click", () => {
    var back = selectedEntry ? selectedEntry.nameEl : null;
    clearSelection();
    if (back) {
      back.focus();
    }
  });
  // The detail is a drawer on a narrow viewport: Escape closes it the way
  // Close does, so the reader is never trapped behind a panel that covers
  // the list they came from. Focus returns to the row that opened it.
  reviewDetailEl.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape" || reviewDetailEl.hidden) {
      return;
    }
    var back = selectedEntry ? selectedEntry.nameEl : null;
    clearSelection();
    if (back) {
      back.focus();
    }
  });
  agentRowsEl.addEventListener("change", renderRail);

  targetBranchEl.addEventListener("change", () => {
    renderBranchCommands();
    scheduleArgvPreview();
  });
  branchCopyBtnEl.addEventListener("click", () => {
    var text = branchCmdPreEl.textContent || "";
    if (!text) {
      return;
    }
    copyText(text, (ok) => {
      branchCmdStatusEl.textContent = ok
        ? "Copied."
        : "Copy failed — select the commands and copy them manually.";
    });
  });

  reviewsAllOnEl.addEventListener("click", () => {
    setAllReviews(true);
  });
  reviewsAllOffEl.addEventListener("click", () => {
    setAllReviews(false);
  });

  suggestAgentEl.addEventListener("change", () => {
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

  // A press at the bound (1, or the CPU count the hint names) leaves the
  // value where it is, so without a line it reads as a dead button next to
  // a live one. In stack mode the whole stepper is inert: stacked PRs own
  // the job count, the way the TUI draws that row dim. footerStatus is the
  // page's feedback line, the one copy results and launch states use.
  function noteJobsBound(want) {
    if (stackedEl.checked) {
      footerStatusEl.textContent = "Jobs is off with stacked pull requests: turn those off to change it.";
    } else if (want < 1) {
      footerStatusEl.textContent = "Jobs is already at 1.";
    } else if (currentCpus > 0) {
      footerStatusEl.textContent = `Jobs is already at ${fmtCount(currentCpus)} (CPUs).`;
    }
  }
  jobsDecEl.addEventListener("click", () => {
    var want = parseIntOr(jobsEl.value, 1) - 1;
    var clamped = clampJobs(want);
    jobsEl.value = String(clamped);
    if (stackedEl.checked || clamped !== want) {
      noteJobsBound(want);
    }
    scheduleArgvPreview();
  });
  jobsIncEl.addEventListener("click", () => {
    var want = parseIntOr(jobsEl.value, 1) + 1;
    var clamped = clampJobs(want);
    jobsEl.value = String(clamped);
    if (stackedEl.checked || clamped !== want) {
      noteJobsBound(want);
    }
    scheduleArgvPreview();
  });
  reviewsClearFilterEl.addEventListener("click", () => {
    reviewFilterEl.value = "";
    activeSet = "";
    applyFilter();
    reviewFilterEl.focus();
  });

  livePauseBtnEl.addEventListener("click", () => {
    if (!live?.running) {
      return;
    }
    liveControl(live.paused ? "resume" : "pause");
  });
  liveFinishBtnEl.addEventListener("click", () => {
    if (!live?.running) {
      return;
    }
    liveStatusEl.textContent = "Finishing after current reviews…";
    liveControl("finish");
  });
  liveStopBtnEl.addEventListener("click", () => {
    if (!live?.running) {
      return;
    }
    if (!live.stopArmed) {
      live.stopArmed = true;
      liveStopBtnEl.textContent = "Click again to stop";
      liveStopBtnEl.classList.add("armed");
      // The relabel alone is not reliably announced on a focused button.
      var armedNote = "Press Stop again within 3 seconds to stop the run.";
      liveStatusEl.textContent = armedNote;
      setTimeout(() => {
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
  liveBackBtnEl.addEventListener("click", () => {
    switchSection(lastConfigSection, true);
  });
  liveRerunBtnEl.addEventListener("click", () => {
    // Same gates and confirmation as Start run: relaunching is launching.
    askOrLaunch();
  });
  liveFeedAllBtnEl.addEventListener("click", () => {
    setLiveFeedFilter("all");
  });
  liveFeedErrBtnEl.addEventListener("click", () => {
    setLiveFeedFilter("err");
  });
  liveFeedPauseBtnEl.addEventListener("click", () => {
    if (!live) {
      return;
    }
    live.feedPaused = !live.feedPaused;
    // Say how many lines are waiting behind the pause, so a screen-reader
    // user who paused to read is not left guessing whether new output
    // arrived while they read (WCAG 4.1.3). The unpaused label stays
    // short: it is the state the button is in most of the run.
    if (live.feedPaused) {
      var waiting = 0;
      for (var i = 0; i < live.feed.length; i++) {
        if (liveFeedMatches(live.feed[i])) {
          waiting++;
        }
      }
      liveFeedPauseBtnEl.textContent = `Feed paused (${fmtCount(waiting)} shown lines) — Resume feed`;
    } else {
      liveFeedPauseBtnEl.textContent = "Pause feed";
    }
    liveFeedPauseBtnEl.setAttribute("aria-pressed", live.feedPaused ? "true" : "false");
    if (!live.feedPaused) {
      renderLiveFeed();
    }
  });

  launchBtnEl.addEventListener("click", askOrLaunch);
  dryRunBtnEl.addEventListener("click", dryRun);
  // A dialog opened over a disabled or hidden trigger (a failed launch's
  // result over the busy Start, a dry run's over its busy button) restores
  // focus to <body> on close, stranding a keyboard user at the document top
  // (SC 2.4.3). Return it to the opener's live successor instead: Start for
  // the confirm dialog, and the run controls for a result.
  var dialogReturnFocus = null;
  function openDialog(dialog, ret) {
    dialogReturnFocus = ret;
    dialog.showModal();
  }
  function closeDialog(dialog) {
    dialog.close();
    var ret = dialogReturnFocus;
    dialogReturnFocus = null;
    // biome-ignore lint/complexity/useOptionalChain: ret may be null; ?. drops the null guard.
    if (ret && ret.isConnected && !ret.disabled && ret.offsetParent !== null) {
      ret.focus();
    }
  }
  resultCloseEl.addEventListener("click", () => {
    closeDialog(resultPanelEl);
  });
  confirmCancelEl.addEventListener("click", () => {
    closeDialog(confirmDialogEl);
  });
  confirmGoEl.addEventListener("click", () => {
    closeDialog(confirmDialogEl);
    launchRun();
  });
  argvCopyEl.addEventListener("click", () => {
    copyText(argvPreviewEl.textContent || "", (ok) => {
      footerStatusEl.textContent = ok
        ? "Command copied."
        : "Copy failed: select the command and copy it manually.";
    });
  });
  buildLiveTabs();
  syncSwitches();
  // logos.js is async: when it lands after agent marks were drawn with
  // the fallback, swap the vendor SVGs in. When the table is already
  // here (cached, it ran before this module) every mark took its logo
  // directly and there is nothing to upgrade.
  if (!window.LOGO_SVG) {
    var upgradeMarkWraps = () => {
      if (window.LOGO_SVG) {
        upgradeMarks();
      }
    };
    if (document.readyState === "complete") {
      upgradeMarkWraps();
    } else {
      window.addEventListener("load", upgradeMarkWraps, { once: true });
    }
  }

  updateSuggestPreviewState();
  renderBlocked();

  (async function init() {
    renderSection(sectionFromHash());
    // Meta, config, and live state are independent fetches (config with
    // no dir asks the server for its start directory, the same value meta
    // reports), so they run together instead of queueing behind the
    // slowest. Each loader handles its own failure, so none rejects here.
    await Promise.all([loadMeta(), loadConfig(), syncLiveState()]);
    connectLive();
    if (live?.running) {
      switchSection("live");
    }
  })();
})();
