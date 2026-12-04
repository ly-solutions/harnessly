"use strict";

const words = {
  loading: "Загружаем пространства…",
  spaces: "Пространства",
  choose: "Выберите пространство.",
  add: "Добавить пространство",
  addressHint: "Введите ссылку на ваш хаб Harnessly.",
  address: "Адрес хаба",
  next: "Продолжить",
  back: "Назад",
  cancel: "Отмена",
  signIn: "Войти",
  signInAgain: "Войти заново",
  signInBrowser: "Войти через браузер",
  signInHint:
    "Откройте страницу входа. Войдите в нужный аккаунт и подтвердите подключение на странице хаба.",
  signingIn: "Ждём подтверждения в браузере…",
  connecting: "Проверяем адрес хаба…",
  access: "Доступ к этому Mac",
  accessHint:
    "Агент объяснит, зачем ему нужен доступ, и дождётся вашего решения.",
  files: "Файлы",
  filesHint: "Чтение и изменение файлов в папках, которые вы разрешите.",
  computerUse: "Управление компьютером",
  computerUseHint:
    "Просмотр экрана и управление приложениями. macOS может попросить системное разрешение при использовании.",
  browser: "Браузер",
  browserHint: "Работа в общей вкладке браузера в правой панели.",
  configure: "Настроить",
  allowed: "Разрешено",
  ask: "Спрашивать",
  off: "Не спрашивать",
  newRequests: "Новые запросы",
  loadingAccess: "Проверяем настройки доступа…",
  accessUnavailable:
    "Нет связи с Harnessly Agent. Настройки доступа пока недоступны.",
  agentInstallRequired:
    "Harnessly Agent не запускается. Переместите приложение в «Программы» и перезапустите его.",
  installApp: "Переместить в Программы и перезапустить",
  accessLoadsLater:
    "Пространство можно открыть сейчас и настроить доступы позже.",
  folders: "Выбрать папки заранее",
  otherFolder: "Выбрать другую папку…",
  folderChoices: "Папки из домашнего каталога",
  grantedRepositories: "Репозитории с доступом",
  noFolderChoices: "Нет папок для выбора. Вы можете указать другую папку.",
  grantFolders: "Разрешить выбранные",
  gitRepository: "Git-репозиторий",
  permissionRequests: "Запросы доступа",
  allow: "Разрешить",
  deny: "Отказать",
  open: "Открыть пространство",
  remove: "Удалить пространство",
  removeHint:
    "Пространство будет удалено, а доступы отозваны. Данные профиля браузера удалятся при следующем запуске Harnessly.",
  retry: "Повторить",
  unavailable: "Связь с приложением недоступна.",
  finishingSignIn: "Подтверждение получено. Подключаем пространство…",
  reopenSignIn: "Открыть ещё раз",
  copySignIn: "Скопировать ссылку для входа",
  cancelSignIn: "Отменить вход",
  signInCopied: "Ссылка скопирована.",
  signInOpened: "Страница входа открыта в браузере.",
  signInOpenFailed:
    "Не удалось открыть браузер. Скопируйте ссылку и откройте её вручную.",
  signInCanceling: "Отменяем вход…",
};
const t = (key) => words[key];
const screen = document.querySelector("#screen");
const error = document.querySelector("#error");
const status = document.querySelector("#status");
const dialog = document.querySelector("#remove-dialog");

let bootstrap;
let pendingUrl;
let busy = false;
let destinationQueued = false;
let receivingDestination = false;
let deferredDestination = null;

function el(tag, value = "", className = "") {
  const node = document.createElement(tag);
  node.textContent = value;
  node.className = className;
  return node;
}

function button(key, action, className = "") {
  const node = el("button", t(key), className);
  node.type = "button";
  node.addEventListener("click", action);
  return node;
}

function showError(failure) {
  error.textContent =
    typeof failure === "string"
      ? failure
      : failure?.message || t("unavailable");
  error.hidden = false;
}

function view(name, title, description) {
  error.hidden = true;
  const section = el("div", "", "step");
  section.dataset.step = name;
  const heading = el("h1", title);
  heading.tabIndex = -1;
  section.append(heading);
  if (description) section.append(el("p", description));
  screen.replaceChildren(section);
  heading.focus({ preventScroll: true });
  return section;
}

function invoke(command, args) {
  const bridge = window.__TAURI_INTERNALS__;
  if (!bridge) return Promise.reject(new Error(t("unavailable")));
  return bridge.invoke(command, args);
}

async function run(action, progress = "") {
  if (busy) return;
  busy = true;
  error.hidden = true;
  screen.setAttribute("aria-busy", "true");
  status.textContent = progress;
  const controls = [
    ...screen.querySelectorAll(
      "button:enabled:not([data-sign-in-action]), input:enabled, select:enabled",
    ),
  ];
  const focused = document.activeElement;
  for (const control of controls) control.disabled = true;
  try {
    await action();
  } catch (failure) {
    showError(failure);
  } finally {
    busy = false;
    screen.setAttribute("aria-busy", "false");
    status.textContent = "";
    for (const control of controls) control.disabled = false;
    if (focused && controls.includes(focused) && focused.isConnected)
      focused.focus();
    if (deferredDestination) {
      showBootstrapDestination(deferredDestination);
      deferredDestination = null;
    }
    void receiveDestination();
  }
}

async function load(workspaceId, takeDestination = false) {
  bootstrap = await invoke("desktop_bootstrap", { workspaceId, takeDestination });
  pendingUrl = bootstrap.pendingUrl ?? null;
}

async function openWorkspace(workspace) {
  await invoke("desktop_open_workspace", { workspaceId: workspace.id });
  await load();
  showSpaces();
}

function addWorkspace(url = "") {
  const section = view("add", t("add"), t("addressHint"));
  const form = el("form");
  const label = el("label", t("address"));
  label.htmlFor = "hub-url";
  const input = el("input");
  input.id = "hub-url";
  input.name = "url";
  input.placeholder = "https://hub.example.com";
  input.autocomplete = "url";
  input.inputMode = "url";
  input.spellcheck = false;
  input.type = "url";
  input.required = true;
  input.value = url;
  const footer = el("footer");
  if (bootstrap.workspaces.length)
    footer.append(button("back", showSpaces, "subtle"));
  const submit = el("button", t("next"), "primary");
  submit.type = "submit";
  footer.append(submit);
  form.append(label, input, footer);
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    void run(async () => {
      const { workspace } = await invoke("desktop_add_workspace", {
        url: input.value.trim(),
      });
      await load(workspace.id);
      showSignIn(workspace);
    }, t("connecting"));
  });
  section.append(form);
}

function showSpaces() {
  if (!bootstrap.workspaces.length) return addWorkspace(pendingUrl ?? "");
  const section = view("spaces", t("spaces"), t("choose"));
  const list = el("ul");
  for (const workspace of bootstrap.workspaces) {
    const row = el("li", "", "workspace");
    const select = button(
      "open",
      () => {
        if (workspace.signedIn) void run(() => openWorkspace(workspace));
        else showSignIn(workspace);
      },
      "subtle",
    );
    const identity = workspace.accountEmail
      ? `${workspace.accountEmail} · ${workspace.url}`
      : workspace.url;
    select.replaceChildren(el("strong", workspace.name), el("span", identity));
    if (workspace.id === bootstrap.activeWorkspaceId)
      select.setAttribute("aria-current", "true");
    const configure = button(
      workspace.signedIn ? "configure" : "signIn",
      () => {
        if (workspace.signedIn) {
          void run(async () => {
            await load(workspace.id);
            showPermissions(workspace);
          });
        } else {
          showSignIn(workspace);
        }
      },
    );
    configure.setAttribute(
      "aria-label",
      `${configure.textContent} · ${workspace.name}`,
    );
    row.append(select, configure);
    list.append(row);
  }
  const footer = el("footer");
  footer.append(button("add", () => addWorkspace(), "primary"));
  section.append(list, footer);
}

function showSignIn(workspace) {
  const section = view("sign-in", workspace.name, workspace.url);
  const hint = el("p", t("signInHint"), "hint");
  const feedback = el("p", "", "hint");
  feedback.setAttribute("role", "status");
  const actions = el("footer");
  actions.hidden = true;
  const args = { workspaceId: workspace.id };

  const action = (label, kind, message) => {
    const control = button(label, async () => {
      error.hidden = true;
      try {
        await invoke("desktop_sign_in_action", { ...args, action: kind });
        if (message) feedback.textContent = t(message);
      } catch (failure) {
        showError(failure);
      }
    });
    control.dataset.signInAction = kind;
    return control;
  };
  actions.append(
    action("cancelSignIn", "cancel", "signInCanceling"),
    action("copySignIn", "copy", "signInCopied"),
    action("reopenSignIn", "open", "signInOpened"),
  );

  const footer = el("footer");
  footer.append(
    button("back", showSpaces, "subtle"),
    button(
      "signInBrowser",
      () => {
        if (busy) return;
        hint.textContent = t("signingIn");
        feedback.textContent = "";
        startButton.hidden = true;
        startButton.disabled = true;
        let waiting = true;
        const timer = setInterval(async () => {
          try {
            const phase = await invoke("desktop_sign_in_action", {
              ...args,
              action: "status",
            });
            if (!waiting) return;
            if (
              (phase === "waiting" || phase === "open_failed") &&
              actions.hidden
            ) {
              actions.hidden = false;
              actions.querySelector("button:last-child").focus();
            }
            if (phase === "finishing") {
              hint.textContent = t("finishingSignIn");
              feedback.textContent = "";
              actions.hidden = true;
            }
            if (phase === "open_failed" && !feedback.textContent) {
              feedback.textContent = t("signInOpenFailed");
            }
          } catch {
            // The main invocation reports the outcome.
          }
        }, 1000);
        void run(async () => {
          await invoke("desktop_sign_in", args);
          await load(workspace.id);
          showPermissions(workspace);
        }).finally(() => {
          waiting = false;
          clearInterval(timer);
          hint.textContent = t("signInHint");
          feedback.textContent = "";
          actions.hidden = true;
          startButton.hidden = false;
          startButton.disabled = false;
          if (startButton.isConnected) startButton.focus();
        });
      },
      "primary",
    ),
  );
  const startButton = footer.lastElementChild;
  section.append(hint, feedback, footer, actions);
}

function confirmRemoval(workspace) {
  dialog.setAttribute("aria-labelledby", "remove-title");
  dialog.setAttribute("aria-describedby", "remove-description");
  dialog.querySelector("#remove-title").textContent = t("remove");
  dialog.querySelector("#remove-description").textContent =
    `${workspace.name} · ${t("removeHint")}`;
  const cancel = el("button", t("cancel"));
  cancel.value = "cancel";
  cancel.autofocus = true;
  const remove = el("button", t("remove"), "danger");
  remove.value = "remove";
  dialog.querySelector("#remove-actions").replaceChildren(cancel, remove);
  dialog.addEventListener(
    "close",
    () => {
      if (dialog.returnValue !== "remove") return;
      void run(async () => {
        await invoke("desktop_remove_workspace", { workspaceId: workspace.id });
        await load();
        showSpaces();
      });
    },
    { once: true },
  );
  dialog.returnValue = "";
  dialog.showModal();
}

function manageAccess(workspace, action, fields = {}) {
  return invoke("desktop_access", {
    workspaceId: workspace.id,
    request: { action, ...fields },
  });
}

function folderChoices(workspace, refresh) {
  const region = el("div", "", "folder-choices");
  region.id = "folder-choices";
  region.hidden = true;
  const toggle = button(
    "folders",
    () => {
      if (!region.hidden) {
        close();
        return;
      }
      void run(async () => {
        await populate();
        region.hidden = false;
        toggle.setAttribute("aria-expanded", "true");
        region.querySelector("h3").focus();
      });
    },
    "subtle inline-action",
  );
  toggle.setAttribute("aria-controls", region.id);
  toggle.setAttribute("aria-expanded", "false");

  function close() {
    region.hidden = true;
    toggle.setAttribute("aria-expanded", "false");
  }

  async function populate() {
    const { repositories, candidates } = await manageAccess(
      workspace,
      "repositories",
    );
    const heading = el("h3", t("folderChoices"));
    heading.tabIndex = -1;
    const list = el("div", "", "folder-list");
    const ordered = [...candidates].sort(
      (a, b) =>
        Number(Boolean(b.isRepository)) - Number(Boolean(a.isRepository)) ||
        a.name.localeCompare(b.name, "ru"),
    );
    for (const candidate of ordered) {
      const label = el("label", "", "folder-option");
      const input = el("input");
      input.type = "checkbox";
      input.value = candidate.id;
      const copy = el("span");
      copy.append(
        el("strong", candidate.name),
        el("span", candidate.path, "folder-path"),
      );
      if (candidate.isRepository)
        copy.append(el("span", t("gitRepository"), "folder-path"));
      label.append(input, copy);
      list.append(label);
    }
    const apply = button("grantFolders", () => {
      const candidateIds = [...list.querySelectorAll("input:checked")].map(
        (input) => input.value,
      );
      if (candidateIds.length === 0) return;
      void run(async () => {
        await manageAccess(workspace, "grantCandidates", { candidateIds });
        await load(workspace.id);
        await refresh();
        await populate();
        region.querySelector("h3").focus();
      });
    });
    apply.disabled = true;
    list.addEventListener("change", () => {
      apply.disabled = !list.querySelector("input:checked");
    });
    const another = button(
      "otherFolder",
      () => {
        void run(async () => {
          await manageAccess(workspace, "folders");
          await load(workspace.id);
          await refresh();
          await populate();
          region.querySelector("h3").focus();
        });
      },
      "subtle",
    );
    const actions = el("div", "", "permission-actions");
    actions.append(another);
    if (ordered.length) actions.append(apply);
    region.replaceChildren(
      heading,
      ordered.length ? list : el("p", t("noFolderChoices")),
      actions,
    );
    if (repositories.length) {
      const granted = el("ul", "", "granted-repositories");
      for (const repository of repositories) {
        const row = el("li");
        row.append(
          el("strong", repository.name),
          el("span", repository.path, "folder-path"),
        );
        granted.append(row);
      }
      region.append(el("h3", t("grantedRepositories")), granted);
    }
  }

  return { toggle, region };
}

function showPermissions(workspace) {
  const section = view("permissions", workspace.name, t("accessHint"));
  section.append(
    button("signInAgain", () => showSignIn(workspace), "subtle sign-in-again"),
  );
  const heading = el("h2", t("access"));
  const connection = el("p", t("loadingAccess"), "access-status");
  connection.setAttribute("role", "status");
  const installation = button(
    "installApp",
    () => void run(() => invoke("desktop_install_app")),
    "subtle",
  );
  installation.hidden = true;
  const list = el("ul");
  const modes = new Map();
  const requests = el("div", "", "permission-requests");
  let displayedRequests = "";
  const folders = folderChoices(workspace, refresh);
  folders.toggle.disabled = true;
  for (const kind of ["files", "computerUse", "browser"]) {
    const row = el("li");
    row.dataset.permission = kind;
    const copy = el("div");
    copy.append(el("strong", t(kind)), el("p", t(`${kind}Hint`)));
    if (kind === "files") copy.append(folders.toggle);
    row.append(copy);
    const granted = el("span", t("allowed"), "granted");
    granted.hidden = !bootstrap.permissions?.[kind];
    const select = el("select");
    select.disabled = true;
    select.setAttribute("aria-label", `${t("newRequests")} · ${t(kind)}`);
    for (const mode of ["ask", "off"]) {
      const option = el("option", t(mode));
      option.value = mode;
      select.append(option);
    }
    select.addEventListener("change", () => {
      const previous = select.dataset.saved;
      void run(async () => {
        try {
          await manageAccess(workspace, "configure", {
            kind,
            mode: select.value,
          });
          await load(workspace.id);
          await refresh();
        } catch (failure) {
          select.value = previous;
          throw failure;
        }
      });
    });
    modes.set(kind, { select, granted });
    row.append(granted, select);
    list.append(row);
  }

  async function refresh(onlyWhileIdle = false) {
    const state = await manageAccess(workspace, "list");
    if (!section.isConnected || (onlyWhileIdle && busy)) return;
    connection.hidden = true;
    installation.hidden = true;
    for (const [kind, { select, granted }] of modes) {
      const mode = state.policy[kind];
      select.value = mode;
      select.dataset.saved = mode;
      select.disabled = false;
      granted.hidden = !bootstrap.permissions?.[kind];
    }
    folders.toggle.disabled = false;
    const pending = state.requests.filter(
      (request) => modes.has(request.kind) && request.expiresAt > Date.now(),
    );
    const signature = JSON.stringify(pending);
    if (signature === displayedRequests) return;
    displayedRequests = signature;
    requests.replaceChildren();
    if (!pending.length) return;
    const queue = el("ul");
    requests.append(el("h2", t("permissionRequests")), queue);
    for (const request of pending) {
      const row = el("li", "", "permission-request");
      const copy = el("div");
      copy.append(el("strong", t(request.kind)), el("p", request.reason));
      if (request.target)
        copy.append(el("p", request.target, "permission-target"));
      copy.append(
        el(
          "p",
          `Агент ${request.agent.machineId} · Чат ${request.agent.conversationId}`,
        ),
      );
      const actions = el("div", "", "permission-actions");
      for (const decision of ["deny", "allow"]) {
        actions.append(
          button(
            decision,
            () => {
              void run(async () => {
                await manageAccess(workspace, "decide", {
                  requestId: request.requestId,
                  decision,
                });
                await load(workspace.id);
                await refresh();
              });
            },
            decision === "allow" ? "primary" : "subtle",
          ),
        );
      }
      row.append(copy, actions);
      queue.append(row);
    }
  }

  async function poll(initial = false) {
    if (!section.isConnected) return;
    if (initial || (!document.hidden && document.hasFocus() && !busy)) {
      try {
        await refresh(!initial);
      } catch (failure) {
        const needsInstall = failure === "agent_install_required";
        connection.textContent = needsInstall
          ? t("agentInstallRequired")
          : `${t("accessUnavailable")} ${t("accessLoadsLater")}`;
        connection.hidden = false;
        installation.hidden = !needsInstall;
      }
    }
    if (section.isConnected) setTimeout(poll, 3000);
  }

  const footer = el("footer");
  footer.append(
    button("remove", () => confirmRemoval(workspace), "danger subtle"),
    button("back", showSpaces, "subtle"),
    button("open", () => void run(() => openWorkspace(workspace)), "primary"),
  );
  section.append(heading, connection, installation, list, folders.region, requests, footer);
  void poll(true);
}

async function start() {
  view("loading", t("loading"));
  await run(async () => {
    try {
      await load(undefined, true);
    } catch (failure) {
      screen.firstElementChild.append(button("retry", () => void start()));
      throw failure;
    }
    if (showDestination(bootstrap.destination)) return;
    if (pendingUrl) addWorkspace(pendingUrl);
    else showSpaces();
  });
}

function showDestination(destination) {
  if (destination?.kind === "add") {
    addWorkspace(pendingUrl ?? "");
    return true;
  }
  if (destination?.kind === "workspace") {
    const workspace = bootstrap.workspaces.find(
      (workspace) => workspace.id === destination.workspaceId,
    );
    if (workspace) {
      if (workspace.signedIn) showPermissions(workspace);
      else showSignIn(workspace);
      return true;
    }
  }
  return false;
}

function showBootstrapDestination(latest) {
  bootstrap = latest;
  pendingUrl = latest.pendingUrl ?? null;
  showDestination(latest.destination);
}

async function receiveDestination() {
  if (!destinationQueued || busy || !bootstrap || receivingDestination) return;
  destinationQueued = false;
  receivingDestination = true;
  try {
    const latest = await invoke("desktop_bootstrap", { takeDestination: true });
    if (latest.destination) {
      if (busy) deferredDestination = latest;
      else showBootstrapDestination(latest);
    }
  } catch (failure) {
    showError(failure);
  } finally {
    receivingDestination = false;
    if (destinationQueued) void receiveDestination();
  }
}

function queueDestination() {
  destinationQueued = true;
  void receiveDestination();
}

window.addEventListener("focus", queueDestination);
window.addEventListener("harnessly:desktop-link", queueDestination);

void start();
