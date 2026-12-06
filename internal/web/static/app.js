"use strict";

const form = document.querySelector("#exam-filters");
if (form) {
  const size = document.querySelector("#exam-size");
  const result = document.querySelector("#exam-results");
  const feedback = document.querySelector("#exam-feedback");
  const retryButton = feedback.querySelector("button");
  let inFlight;
  let retry;

  function pageSize() {
    if (window.innerWidth <= 680) {
      if (window.innerHeight >= 900) return 4;
      if (window.innerHeight >= 785) return 3;
      return window.innerHeight >= 650 ? 2 : 1;
    }
    if (window.innerHeight >= 735) return 5;
    if (window.innerHeight >= 645) return 4;
    return window.innerHeight >= 560 ? 3 : 2;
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
    const requestURL = new URL(destination);
    requestURL.searchParams.delete("fragment");
    if (!syncForm) requestURL.searchParams.set("fragment", "1");
    feedback.hidden = true;
    result.setAttribute("aria-busy", "true");

    try {
      const reply = await fetch(requestURL, {signal: controller.signal, headers: {"Accept": "text/html"}});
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
      retry = undefined;
    } catch (error) {
      if (inFlight !== controller || error.name === "AbortError") return;
      retry = () => update(destination, {syncForm, replace, focus});
      feedback.hidden = false;
    } finally {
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
  const ticker = setInterval(async () => {
    if (document.hidden) return;
    try {
      const response = await fetch(checkout.dataset.paymentStatus, {headers: {"Accept": "application/json"}});
      if (response.redirected) {
        clearInterval(ticker);
        location.assign(response.url);
        return;
      }
      if (response.ok && (await response.json()).state !== "pending") {
        clearInterval(ticker);
        location.reload();
      }
    } catch {
      // A later local status check can recover from a temporary network error.
    }
  }, 3000);
}

document.querySelector("[data-print-ticket]")?.addEventListener("click", () => window.print());
