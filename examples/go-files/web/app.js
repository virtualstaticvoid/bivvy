// The page works without this script.
const table = document.querySelector("#files");

if (table) {
  const body = table.tBodies[0];
  const headers = [...table.tHead.rows[0].cells];
  const rows = [...body.rows].filter((row) => row.dataset.dir);

  headers.forEach((header, column) => {
    header.querySelector("button").addEventListener("click", () => {
      const down = header.getAttribute("aria-sort") === "ascending";
      headers.forEach((h) => h.removeAttribute("aria-sort"));
      header.setAttribute("aria-sort", down ? "descending" : "ascending");

      const key = (row) => row.cells[column].dataset.key;
      const compare = column === 0
        ? (a, b) => key(a).localeCompare(key(b))
        : (a, b) => key(a) - key(b);
      rows.sort((a, b) =>
        (b.dataset.dir === "true") - (a.dataset.dir === "true") ||
        (down ? -compare(a, b) : compare(a, b)));
      body.append(...rows);
    });
  });

  document.querySelector("#filter").addEventListener("input", (event) => {
    const text = event.target.value.toLowerCase();
    for (const row of rows) {
      row.hidden = !row.cells[0].dataset.key.toLowerCase().includes(text);
    }
  });
}
