// Runs the web page's script outside a browser. TestWebPage starts it with a
// directory holding index.html, app.js and theme.js as the server sends them and
// frames.json, the event frames of one scripted run by step; PAGE_BASE and
// PAGE_TOKEN name the server that answers the page's requests.
//
// The classes below are the parts of a DOM the page uses. Nothing is laid out:
// an element shows unless it, or something around it, is hidden.
const assert = require("node:assert/strict");
const { mkdtempSync, readFileSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const read = (name) => readFileSync(join(process.argv[2], name), "utf8");
const html = read("index.html");
const script = new vm.Script(`"use strict";${read("app.js")}`, { filename: "app.js" });
const themeScript = new vm.Script(`"use strict";${read("theme.js")}`, { filename: "theme.js" });
const frames = JSON.parse(read("frames.json"));

const VOID = new Set(["br", "hr", "img", "input", "link", "meta"]);
const FLAGS = new Set(["checked", "disabled", "hidden", "open"]);

class Text {
  parentElement = null;
  constructor(text) {
    this.textContent = text;
  }
  cloneNode() {
    return new Text(this.textContent);
  }
}

class Element {
  attrs = new Map();
  childNodes = [];
  parentElement = null;
  listeners = new Map();
  style = {};
  className = "";
  title = "";
  checked = false;
  hidden = false;
  open = false;
  scrollTop = 0;
  scrollHeight = 0;
  clientHeight = 0;
  off = false;
  typed = null; // what was put in value
  picked = 0; // a select's option: the element, null for none, 0 for the first

  constructor(page, tag) {
    this.page = page;
    this.tag = tag;
  }

  getAttribute(name) {
    return this.attrs.get(name) ?? null;
  }
  setAttribute(name, value) {
    this.attrs.set(name, String(value));
    if (FLAGS.has(name)) {
      this[name] = true;
    } else if (name === "class") {
      this.className = String(value);
    } else if (name === "title") {
      this.title = String(value);
    }
  }
  removeAttribute(name) {
    this.attrs.delete(name);
  }
  get type() {
    return this.getAttribute("type") ?? "";
  }
  set type(type) {
    this.setAttribute("type", type);
  }
  // A browser takes the focus from what it disables.
  get disabled() {
    return this.off;
  }
  set disabled(off) {
    this.off = off;
    if (off && this.page.focused === this) {
      this.page.focused = null;
    }
  }
  get classList() {
    const names = this.className.split(/\s+/).filter(Boolean);
    const toggle = (name, on = !names.includes(name)) => {
      this.className = [...names.filter((n) => n !== name), ...(on ? [name] : [])].join(" ");
    };
    return {
      toggle,
      add: (name) => toggle(name, true),
      remove: (name) => toggle(name, false),
      contains: (name) => names.includes(name),
    };
  }

  get textContent() {
    return this.childNodes.map((n) => n.textContent).join("");
  }
  set textContent(text) {
    this.replaceChildren(...(String(text) === "" ? [] : [String(text)]));
  }
  get children() {
    return this.childNodes.filter((n) => n instanceof Element);
  }
  get firstElementChild() {
    return this.children[0] ?? null;
  }
  get nextElementSibling() {
    const beside = this.parentElement.children;
    return beside[beside.indexOf(this) + 1] ?? null;
  }
  insertBefore(node, ref) {
    const child = typeof node === "string" ? new Text(node) : node;
    if (child.tag === "#fragment") {
      for (const part of [...child.childNodes]) {
        this.insertBefore(part, ref);
      }
      return child;
    }
    child.parentElement?.removeChild(child);
    this.childNodes.splice(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, 0, child);
    child.parentElement = this;
    return child;
  }
  appendChild(node) {
    return this.insertBefore(node, null);
  }
  append(...nodes) {
    for (const node of nodes) {
      this.insertBefore(node, null);
    }
  }
  replaceChildren(...nodes) {
    for (const node of [...this.childNodes]) {
      this.removeChild(node);
    }
    this.append(...nodes);
  }
  removeChild(node) {
    this.childNodes.splice(this.childNodes.indexOf(node), 1);
    node.parentElement = null;
  }
  remove() {
    this.parentElement?.removeChild(this);
  }
  cloneNode(deep) {
    const copy = new Element(this.page, this.tag);
    for (const [name, value] of this.attrs) {
      copy.setAttribute(name, value);
    }
    if (deep) {
      copy.append(...this.childNodes.map((n) => n.cloneNode(true)));
    }
    return copy;
  }

  // The element and everything around it, innermost first.
  get around() {
    return [this, ...(this.parentElement?.around ?? [])];
  }
  // Every element inside, in document order.
  get inside() {
    return this.children.flatMap((el) => [el, ...el.inside]);
  }
  contains(node) {
    return node.around.includes(this);
  }
  get isConnected() {
    return this.around.at(-1) === this.page.root;
  }
  get offsetParent() {
    const shown = this.around.every((el) => !el.hidden && (el.tag !== "dialog" || el.open));
    return shown ? this.parentElement : null;
  }
  // A tag, classes and attributes, as in `input[role="switch"]`.
  matches(simple) {
    const [, tag, rest] = /^([\w-]*)(.*)$/.exec(simple);
    const tests = rest.match(/\.[\w-]+|\[[^\]]+\]/g) ?? [];
    return (
      (!tag || tag === this.tag) &&
      tests.every((part) => {
        if (part[0] === ".") {
          return this.classList.contains(part.slice(1));
        }
        const [, name, value] = /^\[([\w-]+)(?:="([^"]*)")?\]$/.exec(part);
        return value === undefined ? this.attrs.has(name) : this.attrs.get(name) === value;
      })
    );
  }
  querySelectorAll(selector) {
    const [last, ...outer] = selector.split(" ").reverse();
    return this.inside.filter((el) => {
      let at = el;
      return (
        el.matches(last) &&
        outer.every((simple) => {
          at = at.parentElement?.around.find((up) => up.matches(simple));
          return at;
        })
      );
    });
  }
  querySelector(selector) {
    return this.querySelectorAll(selector)[0] ?? null;
  }

  get options() {
    return this.inside.filter((el) => el.tag === "option");
  }
  get selectedIndex() {
    const at = this.options.indexOf(this.picked);
    return this.picked === null || !this.options.length ? -1 : Math.max(at, 0);
  }
  get value() {
    if (this.tag === "select") {
      return this.options[this.selectedIndex]?.value ?? "";
    }
    return this.typed ?? this.attrs.get("value") ?? (this.tag === "input" ? "" : this.textContent);
  }
  set value(value) {
    if (this.tag === "select") {
      this.picked = this.options.find((o) => o.value === String(value)) ?? null;
    } else {
      this.typed = String(value);
    }
  }
  // A number field's own rules, which its min and step state.
  get validity() {
    const { min, step } = Object.fromEntries(this.attrs);
    const low = this.value !== "" && min !== undefined && Number(this.value) < Number(min);
    return { valid: !low && (step === "any" || Number.isInteger(Number(this.value))) };
  }
  get validationMessage() {
    return this.validity.valid ? "" : "Not a valid number.";
  }
  get text() {
    return this.textContent;
  }
  set text(text) {
    this.textContent = text;
  }

  addEventListener(type, listener) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
  }
  // Whether the browser is to do what it does for the event itself.
  fire(type, more) {
    let goOn = true;
    const event = { type, target: this, preventDefault: () => (goOn = false), ...more };
    for (const el of this.around) {
      for (const listener of el.listeners.get(type) ?? []) {
        listener(event);
      }
    }
    return goOn;
  }
  focus() {
    if (!this.disabled && this.offsetParent) {
      this.page.focused = this;
    }
  }
  click() {
    this.focus();
    if (!this.disabled && this.fire("click") && this.tag === "a") {
      this.page.location.hash = this.getAttribute("href").slice(1);
    }
  }
  select() {}
  showModal() {
    this.open = true;
  }
  // Escape and the page's own buttons both end here.
  close() {
    if (this.open) {
      this.open = false;
      this.page.after(0, () => this.fire("close"));
    }
  }
}

const NAMED = { amp: "&", gt: ">", lt: "<", nbsp: "\u00a0", quot: '"' };
const decode = (text) =>
  text.replace(/&(?:#(\d+)|(\w+));/g, (_, code, name) => {
    assert.ok(code || NAMED[name], `index.html uses &${name};, which this parser does not know`);
    return code ? String.fromCodePoint(Number(code)) : NAMED[name];
  });

function parseInto(root, source) {
  const token =
    /<!--[\s\S]*?-->|<![^>]*>|<\/([\w-]+)\s*>|<([\w-]+)((?:\s+[^\s=>/]+(?:="[^"]*")?)*)\s*(\/?)>|[^<]+/g;
  let at = root;
  for (const [all, close, open, attrs, selfClosing] of source.matchAll(token)) {
    if (close) {
      assert.equal(close, at.tag, `index.html closes <${close}> inside <${at.tag}>`);
      at = at.parentElement;
    } else if (open) {
      const el = at.appendChild(new Element(root.page, open));
      for (const [, name, value] of attrs.matchAll(/([^\s=]+)(?:="([^"]*)")?/g)) {
        el.setAttribute(name, decode(value ?? ""));
      }
      if (!selfClosing && !VOID.has(open)) {
        at = el;
      }
    } else if (all[0] !== "<") {
      at.append(decode(all));
    }
  }
  assert.equal(at, root, `index.html leaves <${at.tag}> open`);
}

// The one lock of the pages of a server. Whoever steals it fails the holder.
let unlock = () => {};
const locks = {
  request: (_, { steal }, hold) => {
    assert.ok(steal);
    unlock();
    hold();
    return new Promise((_, reject) => {
      unlock = () => reject(new Error("stolen"));
    });
  },
};

// Page is one tab: the document, and the clock, requests and event stream that
// its tests drive.
class Page {
  now = 0;
  timers = new Map();
  lastTimer = 0;
  requests = new Set();
  sent = []; // [path, body] of each POST
  answers = new Map(); // path to response data, in place of the server's
  focused = null;
  navigator = { locks };

  // before is the page a reload replaces.
  constructor(before) {
    const page = this;
    this.stored = before?.stored ?? new Map();
    this.root = new Element(this, "#document");
    parseInto(this.root, html);
    const body = this.root.querySelector("body");
    this.document = Object.assign(this.root, {
      body,
      readyState: "complete",
      title: "",
      getElementById: (id) => this.root.inside.find((el) => el.attrs.get("id") === id) ?? null,
      createElement: (tag) => new Element(this, tag),
      createElementNS: (_, tag) => new Element(this, tag),
      createDocumentFragment: () => new Element(this, "#fragment"),
    });
    Object.defineProperty(this.document, "activeElement", {
      get: () => (this.focused?.offsetParent ? this.focused : body),
    });
    const view = new Element(this, "#window");
    let hash = "";
    this.location = {
      get hash() {
        return hash;
      },
      set hash(name) {
        hash = `#${name}`;
        page.after(0, () => view.fire("hashchange"));
      },
    };
    const window = {
      document: this.document,
      location: this.location,
      navigator: this.navigator,
      performance: {
        now: () => this.now,
        getEntriesByType: () => [{ type: before ? "reload" : "navigate" }],
      },
      sessionStorage: {
        getItem: (key) => this.stored.get(key) ?? null,
        setItem: (key, value) => this.stored.set(key, value),
      },
      crypto: globalThis.crypto,
      URLSearchParams,
      addEventListener: (type, listener) => view.addEventListener(type, listener),
      fetch: (path, options) => this.fetch(path, options),
      setTimeout: (run, ms) => this.after(ms, run),
      setInterval: (run, ms) => this.after(ms, run, ms),
      clearTimeout: (id) => this.timers.delete(id),
      clearInterval: (id) => this.timers.delete(id),
      Option: function Option(text, value) {
        const el = new Element(page, "option");
        el.textContent = text;
        el.value = value;
        return el;
      },
      EventSource: class EventSource {
        static CLOSED = 2;
        readyState = 0;
        constructor() {
          page.stream = this;
        }
        close() {
          this.readyState = EventSource.CLOSED;
        }
      },
    };
    window.window = window;
    this.view = view;
    script.runInNewContext(window);
  }

  $(id) {
    const el = this.document.getElementById(id);
    assert.ok(el, `index.html has no #${id}`);
    return el;
  }
  text(id) {
    return this.$(id).textContent;
  }
  get focusedId() {
    return this.document.activeElement.getAttribute("id");
  }
  // The rows of the live review list and agent table, as a reader sees them.
  reviews() {
    return this.$("liveReviewList").children.map((li) =>
      li.children.map((el) => el.textContent).join("|"),
    );
  }
  agents() {
    return this.$("liveAgentsBody").children.map((tr) =>
      tr.children.map((td) => td.textContent).join("|"),
    );
  }

  async reload() {
    this.view.fire("pagehide");
    const page = new Page(this);
    await page.run(1000);
    return page;
  }

  after(ms, run, every) {
    this.timers.set(++this.lastTimer, { at: this.now + (ms ?? 0), run, every });
    return this.lastTimer;
  }
  fetch(path, options) {
    if (options.method === "POST") {
      this.sent.push([path, JSON.parse(options.body)]);
    }
    const canned = this.answers.get(path);
    const request = canned
      ? Promise.resolve({ status: 200, json: async () => ({ code: 0, msg: "", data: canned }) })
      : fetch(process.env.PAGE_BASE + path, {
          ...options,
          headers: { ...options.headers, Authorization: `Bearer ${process.env.PAGE_TOKEN}` },
        }).then(async (res) => {
          const body = await res.text();
          return { status: res.status, json: async () => JSON.parse(body) };
        });
    this.requests.add(request);
    return request.finally(() => this.requests.delete(request));
  }
  // Shows the page or puts another in front of it.
  show(on) {
    this.document.hidden = !on;
    this.document.fire("visibilitychange");
    return this.settle();
  }
  // Puts value in a field and lets the page act on it.
  type(id, value) {
    this.$(id).value = value;
    this.$(id).fire("input");
    return this.run(500);
  }
  reloadConfig() {
    this.$("reloadConfig").focus();
    this.$("dirForm").fire("submit");
    return this.run(500);
  }
  // Lets every request under way be answered and acted on.
  async settle() {
    do {
      await Promise.allSettled(this.requests);
      await new Promise((done) => {
        setImmediate(done);
      });
    } while (this.requests.size);
  }
  async run(ms) {
    const end = this.now + ms;
    await this.settle();
    for (;;) {
      const [id, timer] = [...this.timers].sort((a, b) => a[1].at - b[1].at)[0] ?? [];
      if (!timer || timer.at > end) {
        break;
      }
      this.now = timer.at;
      if (timer.every) {
        timer.at += timer.every;
      } else {
        this.timers.delete(id);
      }
      timer.run();
      await this.settle();
    }
    this.now = end;
  }
  // Delivers the frames the server sent for each step, and lets the page draw.
  async send(...steps) {
    if (this.stream.readyState !== 1) {
      this.stream.readyState = 1;
      this.stream.onopen();
    }
    for (const step of steps) {
      this.deliver(step);
    }
    await this.run(200);
  }
  deliver(step) {
    for (const data of frames[step]) {
      this.stream.onmessage({ data });
    }
  }
}

test("the page loads the server's configuration and previews its command", async () => {
  const page = new Page();
  await page.run(1000);
  assert.equal(page.text("errorText"), "");
  const version = page.root.querySelector(".version").textContent;
  assert.match(version.replace(/\s+/g, " ").trim(), /^Version \S+, protocol 1$/);
  assert.match(page.text("argvPreview"), /^gauntlet -\S/);
  assert.notEqual(page.$("reviewGroups").children.length, 0);
});

test("a theme is applied at once, kept for the next page, and given up again", () => {
  let cookie = "gauntlet-web-1=win2k";
  const open = () => {
    const page = new Page();
    const [root, head] = ["html", "head"].map((tag) => page.root.querySelector(tag));
    Object.defineProperties(page.document, {
      documentElement: { value: root },
      head: { value: head },
      cookie: {
        get: () => cookie,
        set: (set) => {
          cookie = set.split("; ")[0];
        },
      },
    });
    themeScript.runInNewContext({ document: page.document });
    const sheets = () => head.children.filter((el) => el.href === "win2k.css");
    return {
      shown: () => [root.getAttribute("data-theme"), sheets().filter((el) => !el.disabled).length],
      sheets,
      ready: () => page.document.fire("DOMContentLoaded"),
      picked: () => page.$("theme").value,
      pick(theme) {
        page.$("theme").value = theme;
        page.$("theme").fire("change");
      },
    };
  };
  const first = open();
  first.ready();
  assert.deepEqual([first.sheets().length, first.picked()], [0, ""]);
  first.pick("win2k");
  assert.deepEqual(first.shown(), ["win2k", 1]);

  const next = open();
  assert.deepEqual(next.shown(), ["win2k", 1]);
  next.ready();
  assert.equal(next.picked(), "win2k");
  next.pick("");
  assert.deepEqual(next.shown(), [null, 0]);
  next.pick("win2k");
  assert.deepEqual([next.shown(), next.sheets().length], [["win2k", 1], 1]);
  next.pick("");
  assert.deepEqual(open().shown(), [null, 0]);
});

test("a server that is gone leaves no command to copy", async () => {
  const page = new Page();
  await page.run(1000);
  assert.equal(page.$("argvCopy").disabled, false);
  page.fetch = async () => {
    throw new TypeError("Failed to fetch");
  };
  page.$("jobsInc").click();
  await page.run(1000);
  assert.match(page.text("blockedMsg"), /^The server does not answer\./);
  assert.equal(page.text("argvPreview"), "n/a");
  assert.equal(page.$("argvCopy").disabled, true);
  assert.equal(page.$("launchBtn").disabled, true);
});

test("no command older than the form is copied or confirmed", async () => {
  const page = new Page();
  await page.run(1000);
  page.$("launchBtn").disabled = false; // the server has no agent installed
  const copied = [];
  page.navigator.clipboard = { writeText: async (text) => copied.push(text) };
  const turnOn = (id) => {
    page.$(id).checked = true;
    page.$(id).fire("change");
  };
  turnOn("commit");
  page.$("argvCopy").click();
  await page.settle();
  assert.deepEqual(copied, [page.text("argvPreview")]);
  assert.match(copied[0], / --commit /);
  assert.equal(page.text("footerStatus"), "Command copied.");

  page.answers.set("/api/v1/runs/argv", { argv: ["--once", "--push"], blocked: "", dirty: false });
  turnOn("push");
  assert.equal(page.text("footerStatus"), "", "a note about the command before the change stays");
  await page.run(500);
  page.answers.set("/api/v1/runs/argv", { argv: ["--push", "--yolo"], blocked: "", dirty: false });
  turnOn("yolo");
  page.$("launchBtn").click();
  page.$("launchBtn").click();
  await page.settle();
  assert.equal(page.$("confirmDialog").open, true);
  assert.match(page.text("confirmList"), /Commandgauntlet --push --yolo$/);
});

test("a note on a dry run goes with the form it ran", async () => {
  const page = new Page();
  page.answers.set("/api/v1/runs/argv", { argv: ["--once"], blocked: "", dirty: false });
  page.answers.set("/api/v1/runs/dry-run", { argv: ["--once"], output: "Dry run" });
  await page.run(1000);
  page.$("dryRunBtn").click();
  page.view.fire("focus");
  assert.equal(page.text("footerStatus"), "Running dry run…");
  await page.settle();
  assert.equal(page.text("footerStatus"), "Dry run complete.");
  page.$("once").checked = true;
  page.$("once").fire("change");
  assert.equal(page.text("footerStatus"), "");
  page.$("jobsDec").click();
  assert.equal(page.text("footerStatus"), "Jobs is already at 1.");
});

test("a reload keeps the form", async () => {
  let page = new Page();
  await page.run(1000);
  const all = page.text("argvPreview");
  page = await page.reload();
  assert.equal(page.text("argvPreview"), all, "a reload of an untouched form changes it");
  const set = (id, value) => {
    const el = page.$(id);
    el[typeof value === "boolean" ? "checked" : "value"] = value;
    el.fire("change");
  };
  const rows = () => page.$("reviewGroups").querySelectorAll("input");
  page.$("reviewsAllOff").click();
  for (const box of rows().slice(1, 3)) {
    box.checked = true;
    box.fire("change");
  }
  set("yolo", true);
  set("maxFixes", "7");
  set("append", "mind the $PATH");
  set("suggestAgent", "gauntlet");
  set("timeout", "45m");
  await page.run(1000);
  const [command, summary] = [page.text("argvPreview"), page.text("runSummary")];
  assert.match(command, / --timeout 45m .*--max-fixes 7/);
  for (let i = 0; i < 2; i++) {
    page = await page.reload();
    assert.equal(page.text("argvPreview"), command);
    assert.equal(page.text("runSummary"), summary);
    const ticked = rows().map((box) => box.checked);
    assert.deepEqual(ticked.slice(0, 4), [false, true, true, false]);
    assert.equal(page.$("suggestAgent").value, "gauntlet");
    assert.equal(page.$("yolo").getAttribute("aria-checked"), "true");
  }
  const fresh = new Page();
  fresh.stored = page.stored;
  await fresh.run(1000);
  assert.equal(fresh.text("argvPreview"), all);
});

test("no ticked review is said to run them all", async () => {
  const page = new Page();
  await page.run(1000);
  page.$("reviewsAllOff").click();
  assert.match(page.text("runSummary"), /^No review selected, so all \d+ run, /);
});

test("a number that is not one starts nothing", async () => {
  const page = new Page();
  await page.run(500);
  const fine = page.text("blockedMsg");
  for (const id of ["maxFixes", "tokenBudget", "seed"]) {
    await page.type(id, id === "seed" ? "-1" : "2.5");
    const label = page.document.querySelector(`label[for="${id}"]`).textContent;
    assert.equal(page.text("blockedMsg"), `${label}: Not a valid number.`);
    assert.equal(page.$("launchBtn").disabled, true);
    assert.equal(page.text("argvPreview"), "n/a");
    assert.equal(page.$("argvCopy").disabled, true);
    await page.type(id, "");
    assert.equal(page.text("blockedMsg"), fine);
    assert.doesNotMatch(page.text("argvPreview"), /n\/a|--max-fixes|--token-budget/);
  }
  await page.type("usageLimit", "80.5");
  assert.match(page.text("argvPreview"), / --usage-limit 80\.5$/);
  // Past what the server holds: refused, not dropped, which would lift the limit.
  await page.type("tokenBudget", "1e20");
  assert.match(page.text("blockedMsg"), /tokenBudget/);
  assert.equal(page.$("launchBtn").disabled, true);
});

test("nothing runs in a directory that was typed but not read", async () => {
  const page = new Page();
  page.answers.set("/api/v1/runs/argv", { argv: ["--once"], blocked: "", dirty: false });
  await page.run(1000);
  const loaded = page.$("dirInput").value;
  for (const id of ["dirInput", "promptDir"]) {
    const was = page.$(id).value;
    assert.equal(page.$("launchBtn").disabled, false);
    await page.type(id, "/elsewhere");
    assert.match(page.text("blockedMsg"), /has changed: choose Reload config/, id);
    assert.equal(page.$("launchBtn").disabled, true);
    await page.type("append", id);
    const { state } = page.sent.at(-1)[1];
    assert.deepEqual([state.dir, state.promptDir, state.append], [loaded, "", id]);
    await page.type(id, was);
  }
});

test("a prompt directory brings its reviews, and a new one joins only a full list", async () => {
  const dir = mkdtempSync(join(process.argv[2], "prompts-"));
  const write = (name) => writeFileSync(join(dir, `${name}-review.md`), `Review the ${name}.\n`);
  const page = new Page();
  await page.run(1000);
  const boxes = () => page.$("reviewGroups").querySelectorAll("input");
  const ticks = () => boxes().map((box) => box.checked);
  write("a");
  write("b");
  await page.type("promptDir", dir);
  await page.reloadConfig();
  assert.deepEqual(ticks(), [true, true]);
  assert.ok(page.text("argvPreview").includes(` --prompt-dir ${dir}`), page.text("argvPreview"));
  assert.equal(page.focusedId, "reloadConfig");
  write("c");
  await page.reloadConfig();
  assert.deepEqual(ticks(), [true, true, true]);
  boxes()[0].checked = false;
  boxes()[0].fire("change");
  write("d");
  await page.reloadConfig();
  assert.deepEqual(ticks(), [false, true, true, false]);
});

test("suggestions for a repository left meanwhile are not offered", async () => {
  const page = new Page();
  await page.run(1000);
  const data = { suggestions: [{ name: "a-review", reason: "", weight: 1 }], error: "" };
  page.answers.set("/api/v1/config/suggest-preview", data);
  page.$("suggestPreviewBtn").click();
  await page.settle();
  assert.equal(page.$("suggestResults").hidden, false);

  const answer = page.fetch;
  let release;
  page.fetch = (path, options) =>
    path.endsWith("/suggest-preview")
      ? new Promise((done) => {
          release = () => done(answer.call(page, path, options));
        })
      : answer.call(page, path, options);
  page.$("suggestPreviewBtn").click();
  page.$("dirInput").value = mkdtempSync(join(process.argv[2], "other-"));
  await page.reloadConfig();
  release();
  await page.run(0);
  assert.equal(page.$("suggestResults").hidden, true);
  assert.equal(page.text("suggestStatus"), "");
  assert.equal(page.$("suggestPreviewBtn").disabled, false);
});

test("the skip link keeps the section", async () => {
  const page = new Page();
  await page.run(1000);
  page.$("navLive").click();
  await page.run(0);
  page.root.querySelector(".skip-link").click();
  await page.run(0);
  assert.equal(page.focusedId, "main");
  assert.equal(page.location.hash, "#live");
  assert.equal(page.root.querySelector('[data-panel="live"]').hidden, false);
});

test("the suggester chooses in place of a full selection, beside a partial one", async () => {
  const page = new Page();
  await page.run(1000);
  const all = page.text("runSummary");
  assert.match(all, /^All \d+ reviews, /);
  const turn = async (id, on) => {
    page.$(id).checked = on;
    page.$(id).fire("change");
    await page.run(1000);
    return page.text("runSummary");
  };
  assert.match(await turn("suggestOn", true), /^The suggester chooses the reviews, /);
  assert.match(page.text("reviewCount"), /^0 of /);
  assert.match(page.text("argvPreview"), / --suggest (?!-r)/);
  assert.equal(await turn("suggestOn", false), all);
  const first = page.$("reviewGroups").querySelector("input");
  first.checked = false;
  first.fire("change");
  assert.match(await turn("suggestOn", true), /^\d+ of \d+ reviews and what the suggester picks, /);
  assert.match(page.text("argvPreview"), / --suggest -r /);
});

test("a page with no run holds no timer", async () => {
  const page = new Page();
  await page.send("connect");
  await page.run(5000);
  assert.equal(page.timers.size, 0);
});

test("a review is running until its last worker ends", async () => {
  const page = new Page();
  await page.send("start");
  assert.deepEqual(page.reviews(), ["Running|doc-review|claude"]);
  assert.deepEqual(page.agents(), [
    "claude|doc-review +1|00:00|0|0|n/a|n/a",
    "codex|—|—|0|0|n/a|n/a",
  ]);
  assert.equal(page.$("liveAgentsBody").children[0].children[0].title, "claude");
  await page.send("first ends");
  assert.deepEqual(page.reviews(), ["Running|doc-review|claude"]);
  assert.equal(page.text("liveTitle"), "1 of 3 reviews finished");
  await page.send("last ends");
  assert.deepEqual(page.reviews(), ["Failed|doc-review|claude ×2"]);
  await page.send("finish");
  assert.equal(page.text("liveState"), "Finished with failures (exit 1)");
  await page.run(5000);
  assert.equal(page.timers.size, 0, "a finished run leaves a timer");
});

test("a retry on another agent ends the first agent's run", async () => {
  const page = new Page();
  await page.send("start", "first ends", "last ends", "another agent retries");
  assert.deepEqual(page.reviews(), ["Running|doc-review|codex ×2"]);
  // Both ended reviews and the replaced attempt: 10 tokens, 0 and 5.
  assert.match(page.agents()[0], /^claude\|—\|—\|2\|1\|15\|/);
  const late = new Page();
  await late.send("open late, retrying");
  assert.equal(late.agents()[0], "claude|—|—|2|1|15|n/a");
  assert.equal(late.text("statTok"), page.text("statTok"));
  await page.send("retry passes");
  assert.deepEqual(page.reviews(), ["Passed|doc-review|codex ×3"]);
});

test("an agent that resolves a conflict or commits is not idle", async () => {
  const [idleClaude, idleCodex] = ["claude|—|—|1|0|10|n/a", "codex|—|—|0|0|6|n/a"];
  const page = new Page();
  await page.send("resolving");
  assert.deepEqual(page.agents(), [idleClaude, "codex|conflict: doc-review|00:00|0|0|n/a|n/a"]);
  // It is no review: the counts and the review keep what they said.
  assert.equal(page.text("liveTitle"), "1 of 2 reviews finished");
  assert.equal(page.text("statRun"), "0");
  assert.deepEqual(page.reviews(), ["Passed|doc-review|claude"]);
  await page.send("open late, resolving");
  assert.deepEqual(page.agents(), [idleClaude, "codex|conflict: doc-review|02:00|0|0|n/a|n/a"]);
  await page.send("resolved");
  assert.deepEqual(page.agents(), [idleClaude, idleCodex]);
  await page.send("committing");
  assert.deepEqual(page.agents(), ["claude|commit|00:00|1|0|10|n/a", idleCodex]);
  // The step's own end can be dropped: its result ends it too.
  await page.send("committed");
  assert.deepEqual(page.agents(), [idleClaude, idleCodex]);
  await page.send("open late, committed");
  assert.deepEqual(page.agents(), [idleClaude, idleCodex]);
});

test("a page opened during a run draws the whole run", async () => {
  const page = new Page();
  await page.send("open late");
  assert.equal(page.text("liveRunId"), "run run-1");
  assert.equal(page.text("liveTitle"), "1 of 3 reviews finished");
  assert.equal(page.text("liveElapsed"), "05:00");
  assert.deepEqual(page.reviews(), ["Running|doc-review|claude"]);
  assert.equal(page.agents()[0], "claude|doc-review|05:00|1|0|10|n/a");
  assert.equal(page.text("liveFeedEmpty"), "Lines from before this page connected are not shown.");
});

test("a token rate blends what each report measures", async () => {
  const page = new Page();
  await page.send("open late");
  await page.run(1800);
  await page.send("usage"); // 1,000 tokens in the review's 302 seconds
  await page.run(1800);
  await page.send("more usage"); // 1,000 more in 2
  const blend = Math.round(0.6 * (1000 / 302) + 0.4 * (1000 / 2));
  assert.equal(page.agents()[0], `claude|doc-review|05:04|1|0|2,010|${blend}`);
});

test("a launch from another tab replaces the last run", async () => {
  const page = new Page();
  await page.send("start", "first ends", "last ends", "finish");
  page.$("liveTabs").children[2].click();
  assert.equal(page.reviews().length, 1);
  await page.send("restart");
  assert.equal(page.text("liveRunId"), "run run-2");
  assert.equal(page.text("liveTitle"), "0 reviews finished");
  assert.equal(page.text("liveState"), "Running");
  assert.deepEqual([page.reviews(), page.agents()], [[], []]);
  await page.send("start");
  assert.deepEqual(page.reviews(), ["Running|doc-review|claude"], "the last run's filter stays");
});

test("a run being stopped says so, after a reload too", async () => {
  for (const steps of [["start", "stopping"], ["open late, stopping"]]) {
    const page = new Page();
    page.$("navLive").click();
    await page.send(...steps);
    assert.equal(page.text("liveState"), "Stopping");
    for (const id of ["livePauseBtn", "liveFinishBtn", "liveStopBtn"]) {
      assert.equal(page.$(id).disabled, true, id);
    }
    await page.send("finish");
    assert.match(page.text("liveState"), /exit 1/);
  }
});

test("Stop waits its whole time for the second press", async () => {
  const page = new Page();
  page.$("navLive").click();
  await page.send("start");
  const armed = () => page.text("liveStopBtn") === "Click again to stop";
  const stop = page.$("liveStopBtn");
  page.fetch = async () => {
    throw new TypeError("Failed to fetch");
  };
  stop.click();
  stop.click();
  await page.run(2000);
  assert.equal(armed(), false);
  stop.click();
  await page.run(2900);
  assert.equal(armed(), true);
  await page.run(100);
  assert.equal(armed(), false);
});

test("a failure the runner reports is marked in the feed", async () => {
  const page = new Page();
  page.$("navLive").click();
  await page.send("start", "narration");
  const lines = () => page.$("liveFeed").children.map((li) => li.textContent);
  const failed = "runner! MERGE CONFLICT: doc-review kept on branch review/doc (a.go)";
  assert.deepEqual(lines(), ["runnerRunning doc-review with claude", failed]);
  const [plain, bad] = page.$("liveFeed").children.map((li) => li.getAttribute("data-k"));
  assert.deepEqual([plain, bad], ["Result", "Error"]);
});

test("a run whose reviews are still being chosen says so", async () => {
  const page = new Page();
  await page.send("suggesting");
  assert.equal(page.text("liveState"), "Starting");
  assert.equal(page.text("liveReviewEmpty"), "The suggester is choosing reviews.");
  assert.equal(page.$("liveStopBtn").disabled, false);
});

test("a run that could not start says why", async () => {
  for (const steps of [["suggesting", "refused"], ["open late, refused"]]) {
    const page = new Page();
    page.$("navLive").click();
    await page.send(...steps);
    assert.equal(page.text("liveState"), "Ended early (exit 75)");
    assert.equal(page.text("liveStatus"), "/repo is locked by another run");
  }
});

test("the run's command is quoted for a shell", async () => {
  const page = new Page();
  await page.send("start");
  assert.equal(page.text("liveArgv"), "gauntlet --append 'don'\\''t stop' --once");
});

test("a page out of sight draws nothing until it is back", async () => {
  const page = new Page();
  await page.send("start");
  await page.show(false);
  await page.send("first ends");
  await page.run(5000);
  assert.equal(page.timers.size, 0);
  assert.equal(page.text("statDone"), "0");
  await page.show(true);
  assert.equal(page.text("statDone"), "1");
});

test("of the pages out of sight only the last keeps its stream", async () => {
  const pages = [new Page(), new Page(), new Page()];
  for (const page of pages) {
    await page.send("start");
    await page.show(false);
    page.deliver("first ends");
  }
  await pages[0].run(200);
  const streams = () => pages.map((page) => page.stream.readyState === 1);
  assert.deepEqual(streams(), [false, false, true]);
  assert.equal(pages[0].document.title, "gauntlet");
  await pages[2].run(200);
  assert.match(pages[2].document.title, /^\(1 of 3\) Running/);

  await pages[0].show(true);
  await pages[0].send("open late");
  assert.equal(pages[0].text("liveTitle"), "1 of 3 reviews finished");
  assert.deepEqual(streams(), [true, false, true]);
  await pages[0].show(false);
  assert.deepEqual(streams(), [true, false, false]);
});

test("a server that came back without the run takes the run away", async () => {
  const page = new Page();
  page.$("navLive").click();
  await page.send("start", "finish");
  page.stream.readyState = 0;
  page.stream.onerror();
  await page.send("connect");
  assert.equal(page.text("liveState"), "No run");
  assert.equal(page.$("liveRerunBtn").hidden, true);
});

test("a dropped stream says so and stops the clocks", async () => {
  const page = new Page();
  await page.send("start");
  page.stream.readyState = 0;
  page.stream.onerror();
  await page.run(5000);
  assert.equal(page.text("liveState"), "Connection lost");
  assert.equal(page.timers.size, 0);
  await page.send("open late");
  assert.equal(page.text("liveState"), "Running");
});

test("closing a result returns focus to Start", async () => {
  const page = new Page();
  page.answers.set("/api/v1/runs/argv", { argv: ["--once"], blocked: "", dirty: false });
  page.answers.set("/api/v1/runs/dry-run", { argv: ["--once"], output: "Dry run" });
  await page.run(1000);
  page.$("dryRunBtn").click();
  await page.settle();
  assert.equal(page.text("resultOutput"), "Dry run");
  assert.equal(page.focusedId, "resultClose");
  page.$("resultPanel").close();
  await page.run(0);
  assert.equal(page.focusedId, "launchBtn");
});

test("Run again starts the finished run's command, not the form's", async () => {
  const page = new Page();
  page.answers.set("/api/v1/runs/current/again", { accepted: true });
  await page.run(1000);
  await page.send("start", "first ends", "last ends", "finish");
  page.$("maxLoops").value = "-1"; // a form that cannot start
  page.$("maxLoops").fire("input");
  await page.run(1000);
  assert.equal(page.$("launchBtn").disabled, true);
  page.sent = [];
  page.$("liveRerunBtn").click();
  assert.deepEqual(page.sent, [
    ["/api/v1/runs/current/again", { argv: ["--append", "don't stop", "--once"] }],
  ]);
});

test("Run again asks before a run that pushes", async () => {
  const page = new Page();
  page.answers.set("/api/v1/runs/current/again", { accepted: true });
  await page.run(1000);
  await page.send("restart", "restart ends");
  page.sent = [];
  page.$("liveRerunBtn").click();
  assert.equal(page.$("confirmDialog").open, true);
  assert.match(page.text("confirmList"), /Commandgauntlet --once --push$/);
  assert.equal(page.text("confirmWarn"), "Commits are pushed to the remote as the run goes.");
  page.$("confirmCancel").click();
  await page.run(0);
  assert.equal(page.focusedId, "liveRerunBtn");
  assert.deepEqual(page.sent, []);
  page.$("liveRerunBtn").click();
  page.$("confirmGo").click();
  assert.deepEqual(page.sent, [["/api/v1/runs/current/again", { argv: ["--once", "--push"] }]]);
});

test("a stopped run counts neither what it cut nor what never started as finished", async () => {
  for (const step of ["stopped", "open late, stopped"]) {
    const page = new Page();
    page.$("navLive").click();
    await page.send(step);
    assert.equal(page.text("liveState"), "Ended early (exit 130)");
    assert.equal(page.text("liveTitle"), "0 of 3 reviews finished", step);
    assert.equal(page.text("statDone"), "0");
    assert.deepEqual(page.reviews(), ["Interrupted|doc-review|claude"], step);
    assert.equal(page.agents()[0], "claude|—|—|0|0|n/a|n/a");
    assert.equal(page.text("liveWaiting"), "2 not started.");
  }
});

test("a review whose work did not land is not a pass", async () => {
  for (const step of ["unmerged", "open late, unmerged"]) {
    const page = new Page();
    page.$("navLive").click();
    await page.send(step);
    assert.equal(page.text("liveState"), "Finished with failures (exit 1)", step);
    assert.equal(page.text("liveTitle"), "2 of 2 reviews finished");
    assert.equal(page.text("statFail"), "1");
    assert.deepEqual(page.reviews(), ["Unmerged|doc-review|claude ×2"], step);
    assert.equal(page.agents()[0], "claude|—|—|2|1|20|n/a");
  }
});

test("a control that goes away hands its focus on", async () => {
  const page = new Page();
  await page.send("start");
  page.$("liveFinishBtn").focus();
  await page.send("finishing");
  assert.equal(page.focusedId, "liveStopBtn");
  await page.send("finish");
  assert.equal(page.focusedId, "liveBackBtn");

  await page.send("start");
  page.$("liveControls").open = true;
  page.$("controlTabs").children[0].focus();
  await page.send("finish");
  assert.equal(page.focusedId, "liveBackBtn");
});

test("a run with no workers says so in place of an empty list", async () => {
  const page = new Page();
  await page.send("start");
  const menu = {
    Rows: [],
    Selected: "",
    Details: [],
    Actions: [{ Action: "jobs", Label: "jobs" }],
  };
  const answer = { runId: "run-1", dir: "/repo", finished: false, menu, history: [] };
  page.answers.set("/api/v1/runs/current/controls?section=Workers&row=", answer);
  page.$("liveControls").open = true;
  const tabs = page.$("controlTabs").children;
  tabs.find((tab) => tab.textContent === "Workers").click();
  await page.settle();
  assert.equal(page.$("controlRow").offsetParent, null);
  assert.match(page.text("controlDetails"), /^No workers yet\./);
  assert.equal(page.$("controlApply").disabled, false);
});
