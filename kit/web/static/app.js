// Keeps focus in an open modal, closes a menu on Escape or a click outside,
// and says so when htmx cannot reach the server. Pages work without it.
(function () {
  "use strict";
  var focusable = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

  function dialog() { return document.querySelector('[role="dialog"][aria-modal="true"]'); }
  function stops(d) {
    return Array.prototype.filter.call(d.querySelectorAll(focusable), function (el) {
      return el.getClientRects().length > 0 && el.getAttribute("aria-hidden") !== "true";
    });
  }

  function opener(menu) {
    return menu.id ? document.querySelector('[aria-controls="' + menu.id + '"]') : null;
  }

  function closeMenu(menu, focus) {
    var button = opener(menu);
    menu.remove();
    if (button) {
      button.setAttribute("aria-expanded", "false");
      if (focus) button.focus();
    }
  }

  function settle() {
    var d = dialog();
    if (d && !d.contains(document.activeElement)) {
      var first = d.querySelector("[autofocus]") || stops(d)[0];
      if (first) first.focus();
    }
  }

  document.addEventListener("keydown", function (e) {
    var d = dialog(), menus = document.querySelectorAll(".menu");
    if (e.key === "Escape") {
      if (menus.length) {
        e.preventDefault();
        menus.forEach(function (m) { closeMenu(m, true); });
      } else if (d && d.querySelector("[data-close]")) {
        e.preventDefault();
        d.querySelector("[data-close]").click();
      }
      return;
    }
    if (e.key !== "Tab" || !d) return;
    var all = stops(d), first = all[0], last = all[all.length - 1];
    if (!first) return;
    if (!d.contains(document.activeElement)) { e.preventDefault(); first.focus(); }
    else if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  });

  document.addEventListener("click", function (e) {
    document.querySelectorAll(".menu").forEach(function (m) {
      var button = opener(m);
      if (m.contains(e.target) || (button && button.contains(e.target))) return;
      closeMenu(m, document.activeElement === document.body || m.contains(document.activeElement));
    });
  });

  function failed() {
    var main = document.querySelector(".main");
    if (!main || main.querySelector("[data-unreachable]")) return;
    var p = document.createElement("p");
    p.className = "alarm";
    p.setAttribute("role", "alert");
    p.setAttribute("data-unreachable", "");
    p.textContent = "Could not reach " + document.title.split(" · ").pop() + ". Try again.";
    main.insertBefore(p, main.firstChild);
  }

  document.addEventListener("htmx:responseError", failed);
  document.addEventListener("htmx:sendError", failed);
  document.addEventListener("DOMContentLoaded", settle);
  document.addEventListener("htmx:afterSettle", settle);
})();
