"use strict";

const form = document.querySelector("#exam-filters");
if (form) {
  const size = document.querySelector("#exam-size");
  const resultSelector = "#exam-results";
  let inFlight;
  const pageSize = () => {
    if (window.innerWidth <= 680) {
      if (window.innerHeight >= 900) return 4;
      if (window.innerHeight >= 785) return 3;
      return window.innerHeight >= 650 ? 2 : 1;
    }
    if (window.innerHeight >= 735) return 5;
    if (window.innerHeight >= 645) return 4;
    return window.innerHeight >= 560 ? 3 : 2;
  };
  function searchURL() {
    const destination = new URL(form.action);
    destination.search = new URLSearchParams(new FormData(form)).toString();
    return destination;
  }
  async function update(destination, updateVenues = false) {
    inFlight?.abort();
    const controller = new AbortController();
    inFlight = controller;
    const requestURL = new URL(destination);
    if (!updateVenues) requestURL.searchParams.set("fragment", "1");
    const result = document.querySelector(resultSelector);
    result.setAttribute("aria-busy", "true");
    try {
      const reply = await fetch(requestURL, {signal: controller.signal, headers: {"Accept": "text/html"}});
      if (!reply.ok || new URL(reply.url).pathname !== destination.pathname) {
        location.assign(destination);
        return;
      }
      const doc = new DOMParser().parseFromString(await reply.text(), "text/html");
      const nextResult = doc.querySelector(resultSelector);
      if (!nextResult) {
        location.assign(destination);
        return;
      }
      result.replaceChildren(...nextResult.children);
      if (updateVenues) {
        document.querySelector("#venue").replaceChildren(...doc.querySelector("#venue").children);
      }
      const shownURL = new URL(reply.url);
      shownURL.searchParams.delete("fragment");
      history.replaceState(null, "", shownURL);
    } catch (error) {
      if (error.name !== "AbortError") location.assign(destination);
    } finally {
      if (inFlight === controller) result.removeAttribute("aria-busy");
    }
  }
  if (String(pageSize()) !== size.value) {
    size.value = String(pageSize());
    const initial = new URL(location.href);
    initial.searchParams.set("size", size.value);
    update(initial);
  }
  form.addEventListener("submit", event => {
    event.preventDefault();
    update(searchURL());
  });
  form.querySelector("#region").addEventListener("change", () => {
    document.querySelector("#venue").value = "";
    update(searchURL(), true);
  });
  document.querySelector(resultSelector).addEventListener("click", event => {
    const link = event.target.closest("[data-exam-page-link]");
    if (!link || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    update(new URL(link.href));
  });
  const reset = form.querySelector("[data-exam-reset]");
  const resetURL = new URL(reset.href);
  resetURL.searchParams.set("size", size.value);
  reset.href = resetURL;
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
