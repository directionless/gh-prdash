// Moves and hides rows the server already rendered. It never builds markup
// from data: rows are only reordered, shown or hidden. A PR row is a
// tr[data-idx]; its LLM review details follow it as tr.llm-detail rows.
(function () {
  "use strict";
  var KEY = "prdash.";
  function load(k, def) {
    try {
      var v = window.localStorage.getItem(KEY + k);
      return v === null ? def : JSON.parse(v);
    } catch (e) {
      return def;
    }
  }
  function save(k, v) {
    try {
      window.localStorage.setItem(KEY + k, JSON.stringify(v));
    } catch (e) {
      // storage unavailable: the page still works, it just forgets
    }
  }

  var lanes = document.getElementById("lanes");
  var drafts = document.getElementById("drafts");
  var lanesView = document.getElementById("lanes-view");
  var flatView = document.getElementById("flat-view");
  if (!lanes || !drafts || !lanesView || !flatView) {
    return;
  }
  var sections = Array.prototype.slice.call(lanesView.querySelectorAll("section[data-lane]"));
  var sort = { k: null, dir: 1 };

  function visibleRows(section) {
    return section.querySelectorAll('tbody tr[data-idx]:not([data-draft="true"])').length;
  }

  function applyDrafts() {
    var on = drafts.checked;
    document.body.classList.toggle("show-drafts", on);
    sections.forEach(function (s) {
      var n = on ? s.querySelectorAll("tbody tr[data-idx]").length : visibleRows(s);
      s.querySelector(".count").textContent = String(n);
      s.hidden = n === 0;
    });
  }

  function applyView() {
    lanesView.hidden = !lanes.checked;
    flatView.hidden = lanes.checked;
  }

  function sortTables() {
    var tables = document.querySelectorAll("table");
    Array.prototype.forEach.call(tables, function (table) {
      var th = sort.k && table.querySelector('th[data-k="' + sort.k + '"]');
      var tbody = table.tBodies[0];
      var rows = Array.prototype.slice.call(tbody.querySelectorAll("tr[data-idx]"));
      var details = {};
      Array.prototype.forEach.call(tbody.querySelectorAll("tr.llm-detail"), function (d) {
        var k = d.getAttribute("data-for");
        (details[k] = details[k] || []).push(d);
      });
      var attr = "data-sort-" + sort.k;
      var str = th && th.getAttribute("data-type") === "str";
      rows.sort(function (a, b) {
        if (!th) {
          return Number(a.dataset.idx) - Number(b.dataset.idx);
        }
        var x = a.getAttribute(attr);
        var y = b.getAttribute(attr);
        var c = str ? x.localeCompare(y) : Number(x) - Number(y);
        return (c || Number(a.dataset.idx) - Number(b.dataset.idx)) * (c ? sort.dir : 1);
      });
      rows.forEach(function (r) {
        tbody.appendChild(r);
        (details[r.dataset.idx] || []).forEach(function (d) {
          tbody.appendChild(d);
        });
      });
      Array.prototype.forEach.call(table.querySelectorAll("th"), function (h) {
        var arrow = h.querySelector(".arrow");
        if (arrow) {
          arrow.textContent = h.getAttribute("data-k") === sort.k ? (sort.dir > 0 ? "▲" : "▼") : "";
        }
      });
    });
  }

  function saveCollapsed() {
    save("collapsed", sections.filter(function (s) {
      return s.classList.contains("collapsed");
    }).map(function (s) {
      return s.dataset.lane;
    }));
  }

  document.addEventListener("click", function (e) {
    var btn = e.target.closest("button[data-detail]");
    if (btn) {
      var detail = document.getElementById(btn.getAttribute("data-detail"));
      if (detail) {
        detail.hidden = !detail.hidden;
        btn.setAttribute("aria-expanded", String(!detail.hidden));
      }
      return;
    }
    var th = e.target.closest("thead th");
    if (th) {
      var k = th.getAttribute("data-k");
      if (sort.k !== k) {
        sort = { k: k, dir: 1 };
      } else if (sort.dir > 0) {
        sort = { k: k, dir: -1 };
      } else {
        sort = { k: null, dir: 1 };
      }
      sortTables();
      return;
    }
    var h2 = e.target.closest("section > h2");
    if (h2) {
      h2.parentElement.classList.toggle("collapsed");
      saveCollapsed();
    }
  });
  lanes.addEventListener("change", function () {
    save("lanes", lanes.checked);
    applyView();
  });
  drafts.addEventListener("change", function () {
    save("drafts", drafts.checked);
    applyDrafts();
  });

  lanes.checked = load("lanes", true) === true;
  drafts.checked = load("drafts", false) === true;
  var saved = load("collapsed", null);
  if (Array.isArray(saved)) {
    sections.forEach(function (s) {
      s.classList.toggle("collapsed", saved.indexOf(s.dataset.lane) >= 0);
    });
  }
  applyView();
  applyDrafts();
})();
