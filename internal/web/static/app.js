"use strict";

const form = document.querySelector("#exam-filters");
if (form) {
  const size = document.querySelector("#exam-size");
  const result = document.querySelector("#exam-results");
  const announcement = document.querySelector("#exam-announcement");
  const feedback = document.querySelector("#exam-feedback");
  const retryButton = feedback.querySelector("button");
  let inFlight;
  let retry;

  function pageSize() {
    // Measure the filters and the rendered rows so wrapped names do not hide pagination.
    const slots = result.querySelector(".exam-slots");
    const compact = window.innerWidth <= 680;
    const bottom = parseFloat(getComputedStyle(document.querySelector("main")).paddingBottom);
    const fixed = slots.getBoundingClientRect().top + scrollY +
      (result.getBoundingClientRect().bottom - slots.getBoundingClientRect().bottom) + bottom;
    const heights = Array.from(slots.querySelectorAll(".exam-row"), row => row.getBoundingClientRect().height);
    const rowHeight = Math.max(compact ? 92 : 62, ...heights);
    const capacity = Math.floor((window.innerHeight - fixed) / rowHeight);
    return Math.max(1, Math.min(compact ? 4 : 5, capacity));
  }
  function searchURL() {
    const destination = new URL(form.action);
    destination.search = new URLSearchParams(new FormData(form)).toString();
    return destination;
  }
  function restoreFilters(nextForm) {
    for (const input of form.elements) {
      const next = nextForm.elements.namedItem(input.name);
      if (!next) continue;
      const selected = next.value;
      if (input instanceof HTMLSelectElement) input.replaceChildren(...next.children);
      if (input.type === "checkbox") input.checked = next.checked;
      else input.value = selected;
    }
  }
  async function update(destination, {syncForm = false, replace = false, focus = false} = {}) {
    inFlight?.abort();
    const controller = new AbortController();
    inFlight = controller;
    let timedOut = false;
    const timeout = setTimeout(() => {
      timedOut = true;
      controller.abort();
    }, 8000);
    const requestURL = new URL(destination);
    requestURL.searchParams.delete("fragment");
    if (!syncForm) requestURL.searchParams.set("fragment", "1");
    feedback.hidden = true;
    result.setAttribute("aria-busy", "true");

    try {
      const reply = await fetch(requestURL, {signal: controller.signal, headers: {"Accept": "text/html"}});
      if (inFlight !== controller) return;
      const shownURL = new URL(reply.url);
      if (shownURL.origin === location.origin && shownURL.pathname === "/login") {
        location.assign(shownURL);
        return;
      }
      if (!reply.ok || shownURL.origin !== location.origin || shownURL.pathname !== destination.pathname) {
        throw new Error("无法读取场次");
      }
      const doc = new DOMParser().parseFromString(await reply.text(), "text/html");
      const nextResult = doc.querySelector("#exam-results");
      const nextForm = syncForm && doc.querySelector("#exam-filters");
      if (inFlight !== controller) return;
      if (!nextResult || (syncForm && !nextForm)) {
        throw new Error("场次格式不正确");
      }
      if (nextForm) restoreFilters(nextForm);
      result.replaceChildren(...nextResult.children);
      shownURL.searchParams.delete("fragment");
      if (shownURL.href !== location.href) {
        if (replace) history.replaceState(null, "", shownURL);
        else history.pushState(null, "", shownURL);
      }
      if (focus) result.querySelector("h2").focus({preventScroll: true});
      if (!replace) announcement.textContent = result.querySelector(".pagination .note").textContent;
      retry = undefined;
    } catch (error) {
      if (inFlight !== controller || (error.name === "AbortError" && !timedOut)) return;
      retry = () => update(destination, {syncForm, replace, focus});
      feedback.hidden = false;
    } finally {
      clearTimeout(timeout);
      if (inFlight === controller) result.removeAttribute("aria-busy");
    }
  }

  if (String(pageSize()) !== size.value) {
    size.value = String(pageSize());
    const initial = new URL(location.href);
    initial.searchParams.set("size", size.value);
    update(initial, {replace: true});
  }
  form.addEventListener("submit", event => {
    event.preventDefault();
    update(searchURL());
  });
  form.querySelector("#region").addEventListener("change", () => {
    document.querySelector("#venue").value = "";
    update(searchURL(), {syncForm: true});
  });
  function primaryClick(event) {
    return event.button === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey;
  }
  result.addEventListener("click", event => {
    const link = event.target.closest("[data-exam-page-link]");
    if (!link || !primaryClick(event)) return;
    event.preventDefault();
    update(new URL(link.href), {focus: event.detail === 0});
  });
  const reset = form.querySelector("[data-exam-reset]");
  const resetURL = new URL(reset.href);
  resetURL.searchParams.set("size", size.value);
  reset.href = resetURL;
  reset.addEventListener("click", event => {
    if (!primaryClick(event)) return;
    event.preventDefault();
    update(resetURL, {syncForm: true});
  });
  retryButton.addEventListener("click", () => retry?.());
  window.addEventListener("popstate", () => update(new URL(location.href), {syncForm: true, replace: true}));
}

const checkout = document.querySelector("[data-payment-status]");
if (checkout) {
  const network = checkout.querySelector("[data-payment-network]");
  const code = checkout.querySelector("[data-payment-code]");
  function hideCode() { if (code) code.hidden = true; }
  if (!navigator.onLine) { hideCode(); network.hidden = false; }
  const statusURL = new URL(checkout.dataset.paymentStatus, location.origin);
  let timer;
  let running = false;
  let finished = false;
  let delay = 3000;

  function schedule(wait) {
    clearTimeout(timer);
    if (!running && !finished && !document.hidden && navigator.onLine) {
      timer = setTimeout(checkStatus, wait);
    }
  }

  async function checkStatus() {
    running = true;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 6000);
    try {
      const response = await fetch(statusURL, {signal: controller.signal, headers: {"Accept": "application/json"}});
      const returned = new URL(response.url);
      if (returned.origin === location.origin && returned.pathname === "/login") {
        finished = true;
        returned.searchParams.set("next", location.pathname);
        returned.searchParams.set("expired", "1");
        location.assign(returned);
        return;
      }
      if (!response.ok || returned.href !== statusURL.href) throw new Error("无法查看订单状态");
      const {state, expired} = await response.json();
      if (typeof expired !== "boolean") throw new Error("无法识别订单状态");
      if (expired && checkout.dataset.paymentExpired !== "true") {
        finished = true;
        location.reload();
        return;
      }
      if (state === "paid" || state === "closed") {
        finished = true;
        location.reload();
      } else if (state !== "pending") {
        throw new Error("无法识别订单状态");
      }
      network.hidden = !code || !code.hidden;
      delay = 3000;
    } catch {
      hideCode();
      network.hidden = false;
      delay = Math.min(delay * 2, 30000);
    } finally {
      clearTimeout(timeout);
      running = false;
      schedule(delay);
    }
  }

  function resume() {
    if (!navigator.onLine) { hideCode(); network.hidden = false; }
    schedule(0);
  }
  window.addEventListener("online", resume);
  window.addEventListener("offline", resume);
  document.addEventListener("visibilitychange", resume);
  schedule(delay);
}

for (const once of document.querySelectorAll("form[data-submit-once]")) {
  let sent = false;
  once.addEventListener("submit", event => {
    if (sent) {
      event.preventDefault();
      return;
    }
    sent = true;
    event.submitter?.setAttribute("aria-disabled", "true");
  });
  window.addEventListener("pageshow", () => {
    sent = false;
    once.querySelector("[aria-disabled=true]")?.removeAttribute("aria-disabled");
  });
}

document.querySelector("[data-print-ticket]")?.addEventListener("click", () => window.print());

const permissions = document.getElementById("exam-access");
const showAccess = document.querySelector("[data-show-access]");
if (permissions && showAccess && typeof permissions.showModal === "function") {
  showAccess.hidden = false;
  showAccess.addEventListener("click", () => permissions.showModal());
}

// Fragments are not sent to the server or included in HTTP referrers.
const resetToken = document.querySelector("[data-reset-token]");
if (resetToken) {
  const token = new URLSearchParams(location.hash.slice(1)).get("token");
  if (token && !resetToken.value) resetToken.value = token;
  history.replaceState(null, "", location.pathname);
  if (!/^[A-Za-z0-9_-]{43}$/.test(resetToken.value)) {
    const note = document.createElement("p");
    note.className = "error";
    note.textContent = "重置链接不完整，请重新打开邮件中的链接。";
    resetToken.form.replaceWith(note);
  }
}
