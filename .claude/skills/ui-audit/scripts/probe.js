// The interface audit's probe.
//
// It measures one rendered page and reports what failed, plus a
// summary. It is a screen, not a verdict: a contrast number over a
// gradient is the worst case across that gradient, and the reader
// confirms it against the screenshot before it becomes a finding.
//
// Usage: inject this file into the page (the chrome-devtools tool's
// evaluate_script takes a source path) and read the returned object.
// It never throws — a failure inside it comes back as {"error": ...}.

(() => {
  'use strict';

  const CONTRAST_NORMAL = 4.5;
  const CONTRAST_LARGE = 3.0;
  const LARGE_PX = 24;
  const LARGE_BOLD_PX = 18.66;
  const MIN_FONT_PX = 12;
  const MAX_CHARS_PER_LINE = 90;
  const MIN_TARGET_PX = 24;
  const MEASURE_MIN_CHARS = 200;

  const parseColor = (value) => {
    if (!value) return null;
    const match = value.match(/rgba?\(([^)]+)\)/);
    if (!match) return null;
    const parts = match[1].split(/[,\s/]+/).filter(Boolean).map(Number);
    if (parts.length < 3 || parts.some(Number.isNaN)) return null;
    return {r: parts[0], g: parts[1], b: parts[2], a: parts.length > 3 ? parts[3] : 1};
  };

  const composite = (fg, bg) => ({
    r: fg.r * fg.a + bg.r * (1 - fg.a),
    g: fg.g * fg.a + bg.g * (1 - fg.a),
    b: fg.b * fg.a + bg.b * (1 - fg.a),
    a: 1,
  });

  const luminance = (c) => {
    const channel = (v) => {
      v /= 255;
      return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4);
    };
    return 0.2126 * channel(c.r) + 0.7152 * channel(c.g) + 0.0722 * channel(c.b);
  };

  const contrastRatio = (a, b) => {
    const la = luminance(a);
    const lb = luminance(b);
    const hi = Math.max(la, lb);
    const lo = Math.min(la, lb);
    return (hi + 0.05) / (lo + 0.05);
  };

  const gradientStops = (backgroundImage) => {
    const stops = [];
    const re = /rgba?\([^)]+\)/g;
    let match;
    while ((match = re.exec(backgroundImage)) !== null) {
      const color = parseColor(match[0]);
      if (color) stops.push(color);
    }
    return stops;
  };

  // The painted backgrounds behind an element.
  //
  // The chain is walked from the element outwards and stops at the
  // first layer that covers what is behind it: an image, or an
  // opaque colour. A gradient gives several candidates, because
  // "what is behind this text" has no single answer over a
  // gradient — the caller takes the worst of them and the reader
  // confirms it against the screenshot.
  const backgroundsBehind = (el) => {
    const chain = [];
    let node = el;
    while (node && node !== document.documentElement) {
      const cs = getComputedStyle(node);
      const image = cs.backgroundImage && cs.backgroundImage !== 'none' ? cs.backgroundImage : null;
      const color = parseColor(cs.backgroundColor);
      if (image || (color && color.a > 0)) {
        chain.push({image, color, cls: String(node.className || node.tagName).slice(0, 40)});
        if (image || (color && color.a >= 1)) break;
      }
      node = node.parentElement;
    }

    // Composite from the farthest layer to the nearest.
    let results = [{bg: {r: 255, g: 255, b: 255, a: 1}, src: 'page'}];
    for (let i = chain.length - 1; i >= 0; i--) {
      const layer = chain[i];
      const next = [];
      for (const below of results) {
        const under = layer.color && layer.color.a > 0 ? composite(layer.color, below.bg) : below.bg;
        if (layer.image) {
          for (const stop of gradientStops(layer.image)) {
            next.push({bg: composite(stop, under), src: 'gradient ' + layer.cls});
          }
        } else {
          next.push({bg: under, src: 'solid ' + layer.cls});
        }
      }
      results = next;
    }
    return results;
  };

  // An element owns text when it has a direct text node with
  // something in it. A label that carries an icon — a nav item, a
  // badge, a button — owns text and has element children, and
  // skipping those left most of the page unmeasured.
  const ownText = (el) => {
    let out = '';
    for (const node of el.childNodes) {
      if (node.nodeType === 3 && node.textContent.trim()) {
        out += node.textContent.trim() + ' ';
      }
    }
    return out.trim();
  };

  const isVisible = (el, cs) => {
    if (cs.visibility === 'hidden' || cs.display === 'none') return false;
    if (parseFloat(cs.opacity) < 0.1) return false;
    const rect = el.getBoundingClientRect();
    return rect.width >= 1 && rect.height >= 1;
  };

  const classOf = (el) => String(el.className || '').slice(0, 40);

  const scrollableAncestor = (el) => {
    let node = el.parentElement;
    while (node && node !== document.documentElement) {
      const overflow = getComputedStyle(node).overflowX;
      if (overflow === 'auto' || overflow === 'scroll' || overflow === 'hidden') return node;
      node = node.parentElement;
    }
    return null;
  };

  // A scroll container between the element and its card means the
  // content is meant to reach past the card's edge — that is what
  // the scroll container is for.
  const scrollContainerWithin = (el, card) => {
    let node = el.parentElement;
    while (node && node !== card) {
      const overflow = getComputedStyle(node).overflowX;
      if (overflow === 'auto' || overflow === 'scroll' || overflow === 'hidden') return node;
      node = node.parentElement;
    }
    return null;
  };

  const cardAncestor = (el) => {
    let node = el.parentElement;
    while (node && node !== document.documentElement) {
      if (node.classList && node.classList.contains('card')) return node;
      node = node.parentElement;
    }
    return null;
  };

  const isInteractive = (el) => {
    const tag = el.tagName;
    if (tag === 'BUTTON' || tag === 'A' || tag === 'INPUT' || tag === 'SELECT' || tag === 'TEXTAREA') return true;
    return typeof el.getAttribute === 'function' && el.getAttribute('role') === 'button';
  };

  const charsPerLine = (el) => {
    const cs = getComputedStyle(el);
    const canvas = document.createElement('canvas');
    const ctx = canvas.getContext('2d');
    if (!ctx) return 0;
    ctx.font = cs.fontStyle + ' ' + cs.fontWeight + ' ' + cs.fontSize + ' ' + cs.fontFamily;
    const text = (el.textContent || '').trim();
    if (!text.length) return 0;
    const width = ctx.measureText(text).width;
    return width > 0 ? Math.floor(el.getBoundingClientRect().width / (width / text.length)) : 0;
  };

  try {
    const failures = {
      contrast: [],
      smallText: [],
      overflowViewport: [],
      overflowCard: [],
      longMeasure: [],
      smallTargets: [],
    };

    let textNodes = 0;
    let worstContrast = 21;
    let smallestTextPx = 999;

    // Every piece of text on the page.
    const leaves = [];
    document.querySelectorAll('*').forEach((el) => {
      const text = ownText(el);
      if (!text) return;
      const cs = getComputedStyle(el);
      if (!isVisible(el, cs)) return;
      leaves.push({el, text, cs});
    });

    leaves.forEach((leaf) => {
      textNodes++;
      const size = parseFloat(leaf.cs.fontSize);
      const weight = parseInt(leaf.cs.fontWeight, 10) || 400;
      const large = size >= LARGE_PX || (size >= LARGE_BOLD_PX && weight >= 700);
      const need = large ? CONTRAST_LARGE : CONTRAST_NORMAL;
      const fg = parseColor(leaf.cs.color);
      if (fg) {
        const backgrounds = backgroundsBehind(leaf.el);
        let worst = Infinity;
        let worstBackground = backgrounds[0];
        for (const candidate of backgrounds) {
          const painted = fg.a < 1 ? composite(fg, candidate.bg) : fg;
          const value = contrastRatio(painted, candidate.bg);
          if (value < worst) {
            worst = value;
            worstBackground = candidate;
          }
        }
        if (worst < worstContrast) worstContrast = worst;
        if (worst < need) {
          const rect = leaf.el.getBoundingClientRect();
          failures.contrast.push({
            text: leaf.text.slice(0, 60),
            cls: classOf(leaf.el),
            fg: leaf.cs.color,
            // The background the ratio was measured against, so a
            // reader who recomputes it gets the same number.
            bg: 'rgb(' + Math.round(worstBackground.bg.r) + ', ' + Math.round(worstBackground.bg.g) + ', ' + Math.round(worstBackground.bg.b) + ')',
            bgSource: worstBackground.src,
            ratio: Math.round(worst * 100) / 100,
            need,
            fontSize: size,
            box: [Math.round(rect.left), Math.round(rect.top + window.scrollY), Math.round(rect.right), Math.round(rect.bottom + window.scrollY)],
          });
        }
      }
      if (size < smallestTextPx) smallestTextPx = size;
      if (size < MIN_FONT_PX) {
        failures.smallText.push({
          text: leaf.text.slice(0, 60),
          cls: classOf(leaf.el),
          fontSize: size,
        });
      }
    });

    // Content that reaches past the window with nothing to scroll it,
    // and content that reaches past the card it belongs to.
    // The layout viewport. window.innerWidth grows to the document's
    // scroll width when a page is wider than the window, so
    // measuring against it says a page that overflows by forty
    // pixels does not.
    const viewportWidth = document.documentElement.clientWidth;
    document.querySelectorAll('*').forEach((el) => {
      const cs = getComputedStyle(el);
      if (!isVisible(el, cs)) return;
      const rect = el.getBoundingClientRect();
      const label = (el.innerText || '').trim().slice(0, 60);

      if (rect.right > viewportWidth + 1 && !scrollableAncestor(el)) {
        failures.overflowViewport.push({
          tag: el.tagName,
          cls: classOf(el),
          text: label,
          right: Math.round(rect.right),
          over: Math.round(rect.right - viewportWidth),
        });
      }

      if (!leaves.some((leaf) => leaf.el === el) && !isInteractive(el)) return;

      const card = cardAncestor(el);
      if (!card) return;
      if (scrollContainerWithin(el, card)) return;
      const cardRect = card.getBoundingClientRect();
      const over = Math.max(rect.right - cardRect.right, cardRect.left - rect.left);
      if (over > 2) {
        failures.overflowCard.push({
          tag: el.tagName,
          cls: classOf(el),
          text: label,
          cardRight: Math.round(cardRect.right),
          over: Math.round(over),
        });
      }
    });

    // The measure: how many characters a line of prose runs to.
    document.querySelectorAll('p').forEach((el) => {
      const text = (el.textContent || '').trim();
      if (text.length < MEASURE_MIN_CHARS) return;
      const cs = getComputedStyle(el);
      if (!isVisible(el, cs)) return;
      const perLine = charsPerLine(el);
      if (perLine > MAX_CHARS_PER_LINE) {
        failures.longMeasure.push({
          sel: el.tagName.toLowerCase() + (el.className ? '.' + classOf(el).split(' ').join('.') : ''),
          charsPerLine: perLine,
          fontSize: parseFloat(cs.fontSize),
        });
      }
    });

    // Targets too small to hit on a phone.
    document.querySelectorAll('button, a, input, select, textarea, [role="button"]').forEach((el) => {
      const cs = getComputedStyle(el);
      if (!isVisible(el, cs)) return;
      if (cs.display === 'inline') return;
      const rect = el.getBoundingClientRect();
      if (rect.width < MIN_TARGET_PX || rect.height < MIN_TARGET_PX) {
        failures.smallTargets.push({
          tag: el.tagName,
          cls: classOf(el),
          text: (el.innerText || el.value || '').trim().slice(0, 40),
          w: Math.round(rect.width),
          h: Math.round(rect.height),
        });
      }
    });

    return {
      url: location.pathname,
      viewport: {width: viewportWidth, height: document.documentElement.clientHeight},
      summary: {
        textNodes,
        worstContrast: Math.round(worstContrast * 100) / 100,
        smallestTextPx: Math.round(smallestTextPx * 100) / 100,
        sideScroll: document.documentElement.scrollWidth > viewportWidth + 1,
      },
      failures,
    };
  } catch (error) {
    return {error: String((error && error.stack) || error)};
  }
})();
