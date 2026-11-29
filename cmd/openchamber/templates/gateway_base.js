(() => {
  const prefix = '/app/openchamber/fngateway';
  window.__OPENCHAMBER_API_BASE_URL__ = location.origin + prefix;

  // 在官方启动屏之前确定飞牛主题，避免浅色系统先闪深色。
  const nativeMatchMedia = window.matchMedia.bind(window);
  const darkColorSchemeQuery = '(prefers-color-scheme: dark)';
  const darkColorSchemeQueries = new Set();

  function resolveHostTheme() {
    try {
      if (window.parent !== window) {
        const parentTheme = window.parent.document.body.getAttribute('theme-mode');
        return parentTheme === 'dark' ? 'dark' : 'light';
      }
    } catch {
      // 跨源宿主无法直接读取时，回退到飞牛写入的本地主题设置。
    }

    try {
      const stored = localStorage.getItem('os-theme-mode') || localStorage.getItem('fnos-theme-mode');
      if (stored === '20') return 'dark';
      if (stored === '10') return 'light';
      if (stored === '30') return nativeMatchMedia(darkColorSchemeQuery).matches ? 'dark' : 'light';
    } catch {
      // 独立浏览器继续使用浏览器原生主题。
    }
    return undefined;
  }

  let hostTheme = resolveHostTheme();

  function applyHostTheme(theme) {
    if (theme !== 'light' && theme !== 'dark') return;
    if (hostTheme === theme) return;
    hostTheme = theme;
    for (const mediaQuery of darkColorSchemeQueries) {
      mediaQuery.dispatchEvent(new MediaQueryListEvent('change', {
        matches: theme === 'dark',
        media: mediaQuery.media
      }));
    }
  }

  window.matchMedia = (query) => {
    const mediaQuery = nativeMatchMedia(query);
    if (query !== darkColorSchemeQuery) return mediaQuery;

    darkColorSchemeQueries.add(mediaQuery);
    return new Proxy(mediaQuery, {
      get(target, property) {
        if (property === 'matches' && hostTheme) return hostTheme === 'dark';
        const value = Reflect.get(target, property, target);
        return typeof value === 'function' ? value.bind(target) : value;
      }
    });
  };

  window.addEventListener('openchamber:fnos-theme', (event) => {
    applyHostTheme(event.detail);
  });

  function resolveGatewayUrl(value, isNavigation = false) {
    // 保留内嵌附件、临时文件和 SVG 片段引用。
    if (/^(?:data:|blob:|#)/i.test(String(value))) return String(value);
    const url = new URL(String(value), document.baseURI);
    const isLocal = ((url.protocol === 'http:' || url.protocol === 'https:') && url.origin === location.origin) ||
      ((url.protocol === 'ws:' || url.protocol === 'wss:') && url.host === location.host);
    const isAppPath = isNavigation || /^(?:\/api(?:\/|$)|\/assets\/|\/health$|\/auth(?:\/|$)|\/sw\.js$|\/manifest[^/]*$|\/(?:favicon[^/]*|apple-touch-icon[^/]*|icon-[^/]*))/.test(url.pathname);
    if (isLocal && isAppPath && url.pathname !== prefix && !url.pathname.startsWith(prefix + '/')) {
      url.pathname = prefix + url.pathname;
    }
    return url.href;
  }

  for (const method of ['pushState', 'replaceState']) {
    const nativeMethod = history[method].bind(history);
    history[method] = (data, unused, url) => nativeMethod(data, unused,
      url == null ? url : resolveGatewayUrl(url, true));
  }

  const nativeFetch = window.fetch;
  window.fetch = (input, options) => {
    if (input instanceof Request) {
      const url = resolveGatewayUrl(input.url);
      return nativeFetch(url === input.url ? input : new Request(url, input), options);
    }
    return nativeFetch(resolveGatewayUrl(input), options);
  };

  for (const name of ['WebSocket', 'EventSource', 'Worker']) {
    const Native = window[name];
    if (!Native) continue;
    window[name] = new Proxy(Native, {
      construct(target, args) {
        args[0] = resolveGatewayUrl(args[0]);
        return Reflect.construct(target, args);
      }
    });
  }

  const nativeOpen = XMLHttpRequest.prototype.open;
  XMLHttpRequest.prototype.open = function (method, url, ...args) {
    return nativeOpen.call(this, method, resolveGatewayUrl(url), ...args);
  };

  for (const [prototype, field] of [
    [HTMLLinkElement.prototype, 'href'],
    [HTMLScriptElement.prototype, 'src'],
    [HTMLImageElement.prototype, 'src'],
    [HTMLSourceElement.prototype, 'src']
  ]) {
    const descriptor = Object.getOwnPropertyDescriptor(prototype, field);
    if (!descriptor?.set) continue;
    Object.defineProperty(prototype, field, {
      ...descriptor,
      set(value) { descriptor.set.call(this, resolveGatewayUrl(value)); }
    });
  }

  const nativeSetAttribute = Element.prototype.setAttribute;
  Element.prototype.setAttribute = function (name, value) {
    const attribute = String(name).toLowerCase();
    const isUrl = (attribute === 'src' && /^(?:IMG|SCRIPT|SOURCE)$/.test(this.tagName)) ||
      (attribute === 'href' && this.tagName === 'LINK');
    return nativeSetAttribute.call(this, name, isUrl ? resolveGatewayUrl(value) : value);
  };

  // 网关页面使用固定子路径，避免上游根作用域 Service Worker 接管飞牛桌面。
  if (navigator.serviceWorker) {
    const register = navigator.serviceWorker.register.bind(navigator.serviceWorker);
    navigator.serviceWorker.register = (script, options = {}) =>
      register(resolveGatewayUrl(script), { ...options, scope: prefix + '/' });
  }
})();
