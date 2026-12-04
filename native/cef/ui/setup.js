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
    "Выберите, чем могут пользоваться агенты этого пространства. Доступы можно изменить позже.",
  files: "Файлы",
  filesHint: "Чтение и изменение файлов в выбранных папках.",
  computerUse: "Управление компьютером",
  computerUseHint:
    "Просмотр экрана и управление приложениями. macOS запросит запись экрана и универсальный доступ в Системных настройках.",
  browser: "Браузер",
  browserHint: "Работа в общей вкладке браузера в правой панели.",
  configure: "Настроить",
  allowed: "Разрешено",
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
      "button:enabled:not([data-sign-in-action]), input:enabled",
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
  }
}

async function load(workspaceId) {
  bootstrap = await invoke(
    "desktop_bootstrap",
    workspaceId ? { workspaceId } : {},
  );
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
        actions.hidden = false;
        startButton.hidden = true;
        startButton.disabled = true;
        actions.querySelector("button:last-child").focus();
        let waiting = true;
        const timer = setInterval(async () => {
          try {
            const phase = await invoke("desktop_sign_in_action", {
              ...args,
              action: "status",
            });
            if (!waiting) return;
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

function showPermissions(workspace) {
  const section = view("permissions", t("access"), t("accessHint"));
  section.append(
    button("signInAgain", () => showSignIn(workspace), "subtle sign-in-again"),
  );
  const list = el("ul");
  for (const permission of ["files", "computerUse", "browser"]) {
    const row = el("li");
    const copy = el("div");
    copy.append(el("strong", t(permission)), el("p", t(`${permission}Hint`)));
    row.append(copy);
    if (bootstrap.permissions?.[permission])
      row.append(el("span", t("allowed"), "granted"));
    const configure = button("configure", () => {
      void run(async () => {
        await invoke("desktop_request_permission", {
          workspaceId: workspace.id,
          permission,
        });
        await load(workspace.id);
        showPermissions(workspace);
        screen
          .querySelector(`button[data-permission="${permission}"]`)
          ?.focus();
      });
    });
    configure.dataset.permission = permission;
    configure.setAttribute(
      "aria-label",
      `${t("configure")} · ${t(permission)}`,
    );
    row.append(configure);
    list.append(row);
  }
  const footer = el("footer");
  footer.append(
    button("remove", () => confirmRemoval(workspace), "danger subtle"),
    button("back", showSpaces, "subtle"),
    button("open", () => void run(() => openWorkspace(workspace)), "primary"),
  );
  section.append(list, footer);
}

async function start() {
  view("loading", t("loading"));
  await run(async () => {
    try {
      await load();
    } catch (failure) {
      screen.firstElementChild.append(button("retry", () => void start()));
      throw failure;
    }
    if (pendingUrl) addWorkspace(pendingUrl);
    else showSpaces();
  });
}

window.addEventListener("focus", () => {
  if (busy || !bootstrap) return;
  void invoke("desktop_bootstrap")
    .then((latest) => {
      if (busy || !latest.pendingUrl || latest.pendingUrl === pendingUrl)
        return;
      bootstrap = latest;
      pendingUrl = latest.pendingUrl;
      addWorkspace(pendingUrl);
    })
    .catch(() => undefined);
});

void start();
