"use strict";

// Runs before the stylesheets paint: use the theme saved in the workspace,
// or the system's light or dark setting when none is saved.
(() => {
  const saved = window.careerHubDesktop?.preferences?.snapshot?.["careerHub.theme"];
  const query = window.matchMedia("(prefers-color-scheme: dark)");
  const apply = () => {
    const theme = saved === "light" || saved === "dark" ? saved : query.matches ? "dark" : "light";
    document.documentElement.dataset.theme = theme;
  };
  apply();
  if (saved !== "light" && saved !== "dark") query.addEventListener("change", apply);
})();
