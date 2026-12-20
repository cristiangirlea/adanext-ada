// Everything shown here is data from chats, models and files: it only ever becomes text, never markup.
const page = document.getElementById("page");
const nav = document.querySelector("nav");
const signOut = document.getElementById("sign-out");

function el(tag, className, ...children) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  node.append(...children);
  return node;
}
const when = (stamp) => new Date(stamp).toLocaleString();
const meta = (...parts) => el("div", "meta", parts.filter(Boolean).join(" · "));

function list(items, row, empty) {
  if (!items.length) return el("p", "empty", empty);
  return el("ul", "", ...items.map((item) => el("li", "", ...row(item))));
}

class Failure extends Error {
  constructor(status, message) { super(message); this.status = status; }
}

// The token lives in this origin's storage, not in a cookie, which other ports of this computer would receive too.
const tokenKey = "ada-session";

async function call(path, body) {
  const options = { headers: { Authorization: "Bearer " + (localStorage.getItem(tokenKey) || "") } };
  if (body !== undefined) {
    options.method = "POST";
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(body);
  }
  let response;
  try {
    response = await fetch("api/" + path, options);
  } catch {
    throw new Failure(0, "Ada is not running. Start it with: ada serve");
  }
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Failure(response.status, data.error || "Ada refused the request.");
  return data;
}

const result = document.getElementById("result");
let current = ""; // the page shown, so a late answer knows whether it belongs to it
let running = 0;
let outdated = false;

// change sends one action. The answer goes above the page, and the page is loaded again once nothing is running.
async function change(path, body, controls) {
  const from = current;
  if (!running++) result.replaceChildren();
  for (const control of controls) control.disabled = true;
  let line, sent = true, done = false;
  try {
    line = el("p", "done", (await call(path, body)).done);
    done = true;
  } catch (error) {
    if (error.status === 401) {
      running--;
      return showSignIn("You are not signed in.");
    }
    sent = error.status !== 0;
    line = el("p", "note", error.message);
  }
  running--;
  if (from !== current) line.prepend(pages[from][0] + ": ");
  if (current) result.append(line);
  if (from === current) {
    if (sent) outdated = true;
    else for (const control of controls) control.disabled = false;
  }
  if (done && controls[0].form) controls[0].form.reset();
  if (!running && outdated) await show(true);
}

function button(label, path, body, ...others) {
  const node = el("button", "", label);
  node.type = "button";
  node.addEventListener("click", () => change(path, body, [node, ...others]));
  return node;
}

// risky asks once more in place, since these cannot be undone here.
function risky(label, path, body) {
  const node = el("button", "", label);
  node.type = "button";
  node.addEventListener("click", () => {
    const no = el("button", "", "Cancel");
    no.type = "button";
    const sure = button("Yes, " + label.toLowerCase(), path, body, no);
    sure.className = "risky";
    const ask = el("span", "", sure, " ", no);
    no.addEventListener("click", () => { ask.replaceWith(node); node.focus(); });
    node.replaceWith(ask);
    no.focus();
  });
  return node;
}
const buttons = (...nodes) => el("div", "actions", ...nodes);

function form(label, send, path, field, options = {}) {
  const input = Object.assign(el("input"), { name: field, required: true, autocomplete: "off", ...options });
  const submit = el("button", "", send);
  const node = el("form", "", el("label", "", label, " ", input), submit);
  node.addEventListener("submit", (event) => {
    event.preventDefault();
    if (!submit.disabled) change(path, { [field]: input.value }, [submit]);
  });
  return node;
}

const pages = {
  people: ["People", async () => {
    const { paired, waiting } = await call("pairings");
    return [
      el("h3", "", "Waiting for a code"),
      list(waiting, (p) => [
        el("div", "title", p.name || p.sender),
        meta(p.channel, p.sender, "until " + when(p.expires)),
      ], "Nobody is waiting."),
      el("p", "meta", "To let someone in, ask them for the code Ada sent them."),
      form("Pairing code", "Pair", "pair", "code", { size: 8 }),
      el("h3", "", "Can talk to Ada"),
      list(paired, (p) => [
        el("div", "title", p.sender), meta(p.channel, "as " + p.user),
        buttons(risky("Remove access", "unpair", { id: p.id })),
      ], "No chat account is paired yet."),
    ];
  }],
  jobs: ["Jobs", async () => {
    const { jobs, runs } = await call("jobs");
    const names = new Map(jobs.map((j) => [j.id, j.name || j.id]));
    return [
      list(jobs, (j) => [
        el("div", "title", j.name || j.id),
        el("div", "body", j.runs),
        meta(j.enabled ? "on" : "off", j.kind, j.spec, "delivery: " + j.target, j.last_run ? "last run " + when(j.last_run) : "not run yet"),
        buttons(button(j.enabled ? "Turn off" : "Turn on", "jobs/enable", { id: j.id, enabled: !j.enabled }), risky("Remove", "jobs/remove", { id: j.id })),
      ], "No scheduled jobs."),
      el("h3", "", "Last runs"),
      list(runs, (r) => [
        el("div", "title", (names.get(r.job) || r.job) + ": " + r.status),
        ...(r.output ? [el("div", "body", r.output)] : []),
        meta(when(r.started), r.delivered ? "delivered" : "not delivered"),
      ], "No runs yet."),
    ];
  }],
  facts: ["Facts", async () => [
    list(await call("facts"), (f) => [
      el("div", "title", f.text), meta(f.source, when(f.added)),
      buttons(risky("Forget", "facts/remove", { id: f.id })),
    ], "Ada has no facts about you yet."),
    form("New fact", "Add", "facts/add", "text", { size: 40 }),
  ]],
  proposals: ["Proposals", async () => [
    list(await call("proposals"), (p) => [
      el("div", "title", p.kind),
      el("div", "body", p.text),
      ...(p.detail ? [el("pre", "body", p.detail)] : []),
      meta(p.id, p.repo, p.verdict && "measured " + p.verdict, when(p.created)),
      ...(p.outside ? [el("p", "note", "This is based on content that did not come from you.")] : []),
      buttons(
        ...(p.kind === "knowledge" ? [] : [button(p.outside ? "Keep anyway" : "Keep", "proposals/keep", { id: p.id, outside: p.outside })]),
        risky("Reject", "proposals/reject", { id: p.id }),
      ),
      ...(p.kind === "knowledge" ? [meta("To keep project knowledge, see ada learn keep.")] : []),
    ], "Nothing is waiting for your decision."),
  ]],
  approvals: ["Approvals", async () => [
    list(await call("approvals"), (a) => [
      el("div", "title", (a.approved ? "Approved: " : "Not approved: ") + a.tool),
      el("div", "body", a.summary),
      meta(a.effect, a.reason, a.by && "by " + a.by, when(a.at)),
    ], "No approvals yet."),
  ]],
};

let shown = 0;
function showSignIn(message) {
  shown++; // a slow answer must not bring the records back
  current = "";
  nav.hidden = signOut.hidden = true;
  result.replaceChildren();
  page.replaceChildren(el("h2", "", "Sign in"), el("p", "", message), el("p", "", "On this computer, run ", el("code", "", "ada desktop"), " and open the link it prints."));
}

// show loads the page the address names. again keeps what is typed and answered on it.
async function show(again = false) {
  const turn = ++shown;
  outdated = false;
  if (!again && !running) result.replaceChildren();
  const name = Object.hasOwn(pages, location.hash.slice(2)) ? location.hash.slice(2) : "people";
  const [title, load] = pages[name];
  current = name;
  for (const link of nav.children) {
    if (link.hash === "#/" + name) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  let content;
  try {
    content = await load();
  } catch (error) {
    if (turn !== shown) return;
    if (error.status === 401) return showSignIn("You are not signed in.");
    content = [el("p", "note", error.message)];
  }
  // A slower answer for a page the person already left must not replace the current one.
  if (turn !== shown) return;
  nav.hidden = signOut.hidden = false;
  document.title = title + " · Ada";
  const typed = again ? [...page.querySelectorAll("input")].map((input) => [input.name, input.value]) : [];
  const focused = again && page.contains(document.activeElement) ? document.activeElement.name : undefined;
  page.replaceChildren(el("h2", "", title), ...content);
  for (const [name, value] of typed) {
    const input = page.querySelector(`input[name="${name}"]`);
    if (input) input.value = value;
  }
  if (focused !== undefined) (focused && page.querySelector(`input[name="${focused}"]`) || result).focus();
}

async function start() {
  for (const [name, [title]] of Object.entries(pages)) {
    const link = el("a", "", title);
    link.href = "#/" + name;
    nav.append(link);
  }
  signOut.addEventListener("click", async () => {
    try {
      await call("sign-out", {});
    } catch (error) {
      // 401 means the session had already ended, so the records must go as well.
      if (error.status !== 401) return page.prepend(el("p", "note", error.message));
    }
    localStorage.removeItem(tokenKey);
    showSignIn("You are signed out.");
  });
  window.addEventListener("hashchange", () => route());
  await route();
}

async function route() {
  const code = location.hash.slice(1);
  if (code && !code.startsWith("/")) {
    // Drop the code from the address bar and the history before using it.
    history.replaceState(null, "", location.pathname);
    try {
      localStorage.setItem(tokenKey, (await call("sign-in", { code })).token);
    } catch (error) {
      return showSignIn(error.message);
    }
  }
  await show();
}
start();
