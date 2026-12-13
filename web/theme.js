// theme.js — a light and a dark surface, chosen by the reader and remembered.
(function () {
  const key = 'assh.theme';
  const motionKey = 'assh.motion';
  const sizeKey = 'assh.size';
  const media = window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null;

  function preferred() {
    return media && media.matches ? 'dark' : 'light';
  }
  function applyTheme(theme) {
    const actual = theme === 'system' ? preferred() : theme;
    document.documentElement.dataset.theme = actual;
    document.documentElement.dataset.themeChoice = theme;
  }
  function applyMotion(on) {
    document.documentElement.classList.toggle('reduce-motion', !!on);
  }
  function applySize(size) {
    document.documentElement.dataset.size = size || 'default';
  }

  const saved = localStorage.getItem(key) || 'system';
  applyTheme(saved);
  applyMotion(localStorage.getItem(motionKey) === '1');
  applySize(localStorage.getItem(sizeKey) || 'default');

  if (media) {
    const onChange = () => {
      if ((localStorage.getItem(key) || 'system') === 'system') applyTheme('system');
    };
    if (media.addEventListener) media.addEventListener('change', onChange);
    else if (media.addListener) media.addListener(onChange);
  }

  window.asshTheme = {
    get() {
      return localStorage.getItem(key) || 'system';
    },
    set(t) {
      if (t === 'system') localStorage.removeItem(key);
      else localStorage.setItem(key, t);
      applyTheme(t);
      window.dispatchEvent(new CustomEvent('assh:theme', { detail: t }));
    },
    toggle() {
      const actual = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
      this.set(actual);
    },
  };

  window.asshMotion = {
    get() {
      return localStorage.getItem(motionKey) === '1';
    },
    set(on) {
      localStorage.setItem(motionKey, on ? '1' : '0');
      applyMotion(on);
    },
  };

  window.asshSize = {
    get() {
      return localStorage.getItem(sizeKey) || 'default';
    },
    set(size) {
      localStorage.setItem(sizeKey, size);
      applySize(size);
    },
  };
})();
