// theme.js — a light and a dark surface, chosen by the reader and remembered.
(function () {
  const key = 'assh.theme';
  const saved = localStorage.getItem(key);
  const dark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  const theme = saved || (dark ? 'dark' : 'light');
  document.documentElement.dataset.theme = theme;

  window.asshTheme = {
    get() {
      return document.documentElement.dataset.theme || 'light';
    },
    set(t) {
      document.documentElement.dataset.theme = t;
      localStorage.setItem(key, t);
      window.dispatchEvent(new CustomEvent('assh:theme', { detail: t }));
    },
    toggle() {
      this.set(this.get() === 'dark' ? 'light' : 'dark');
    },
  };
})();
