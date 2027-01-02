'use strict';
(function () {
  var canvas = document.getElementById('screen');
  var ctx = canvas.getContext('2d');
  var statusEl = document.getElementById('status');
  var homeBtn = document.getElementById('home');
  var bannerEl = document.getElementById('banner');
  var encoder = new TextEncoder();

  // The CSP forbids inline styles, so the layout is set through the CSSOM.
  document.body.style.cssText = 'margin:0;background:#111;color:#ddd;font:13px system-ui,sans-serif';
  // The page fills the window and the screen takes the height that the bar
  // and the banner leave, so the banner never pushes it off the page.
  document.getElementById('app').style.cssText = 'display:flex;flex-direction:column;align-items:center;gap:8px;padding:8px;height:100vh;box-sizing:border-box';
  document.getElementById('stage').style.cssText = 'flex:1;min-height:0;width:100%;display:flex;align-items:center;justify-content:center';
  document.getElementById('bar').style.cssText = 'display:flex;gap:12px;align-items:center';
  bannerEl.style.cssText = 'display:none;max-width:min(640px,100vw);box-sizing:border-box;padding:6px 10px;border:1px solid #a66;border-radius:4px;background:#3a1d1d;color:#fcc';
  canvas.style.cssText = 'max-height:100%;max-width:100%;touch-action:none;background:#000;outline:none';

  var KEYS = {
    Digit0: 39, Enter: 40, Escape: 41, Backspace: 42, Tab: 43, Space: 44,
    ArrowRight: 79, ArrowLeft: 80, ArrowDown: 81, ArrowUp: 82, ShiftLeft: 225
  };
  var i;
  for (i = 0; i < 26; i++) KEYS['Key' + String.fromCharCode(65 + i)] = 4 + i;
  for (i = 1; i <= 9; i++) KEYS['Digit' + i] = 29 + i;

  var TAG_CONFIG = 1, TAG_KEY = 2, TAG_DELTA = 3, TAG_SEED = 4;
  var IN_TOUCH = 0x03, IN_BUTTON = 0x04, IN_KEY = 0x06;

  var ws = null;
  var decoder = null;
  var lastConfig = null;
  var recovering = false;
  var needKey = true;
  var timestamp = 0;
  var closedReason = '';
  var pointerDown = false;

  function setStatus(s) { if (statusEl.textContent !== s) statusEl.textContent = s; }

  // The bridge sends the banner text with the input state.
  function setInputBlocked(blocked, message) {
    bannerEl.textContent = blocked ? (message || '') : '';
    bannerEl.style.display = blocked ? 'block' : 'none';
  }

  function send(tag, obj) {
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    var body = encoder.encode(JSON.stringify(obj));
    var msg = new Uint8Array(body.length + 1);
    msg[0] = tag;
    msg.set(body, 1);
    ws.send(msg);
  }

  function draw(img, w, h) {
    if (canvas.width !== w || canvas.height !== h) {
      canvas.width = w;
      canvas.height = h;
    }
    ctx.drawImage(img, 0, 0, w, h);
  }

  function hex2(b) { return (b < 16 ? '0' : '') + b.toString(16); }

  function resetDecoder() {
    if (decoder && decoder.state !== 'closed') decoder.close();
    decoder = null;
    lastConfig = null;
    recovering = false;
    needKey = true;
  }

  function configure(desc) {
    if (typeof VideoDecoder === 'undefined' || desc.length < 4) {
      setStatus('Stream error');
      return;
    }
    if (!decoder || decoder.state === 'closed') {
      decoder = new VideoDecoder({
        output: function (frame) {
          recovering = false;
          draw(frame, frame.displayWidth, frame.displayHeight);
          frame.close();
        },
        error: function () {
          // The decoder is closed now. Rebuild it once from the last config;
          // decoding resumes at the next keyframe. A second error before any
          // frame decodes means the config itself is bad.
          decoder = null;
          needKey = true;
          if (lastConfig && !recovering) {
            recovering = true;
            try { configure(lastConfig); return; } catch (e) { /* fall through */ }
          }
          setStatus('Stream error');
        }
      });
    }
    lastConfig = desc;
    decoder.configure({
      codec: 'avc1.' + hex2(desc[1]) + hex2(desc[2]) + hex2(desc[3]),
      description: desc,
      optimizeForLatency: true
    });
    needKey = true;
  }

  function onBinary(data) {
    if (data.length === 0) return;
    var tag = data[0];
    var payload = data.subarray(1);
    if (tag === TAG_CONFIG) {
      configure(payload);
    } else if (tag === TAG_KEY || tag === TAG_DELTA) {
      if (!decoder || decoder.state !== 'configured') return;
      if (tag === TAG_DELTA && needKey) return;
      decoder.decode(new EncodedVideoChunk({
        type: tag === TAG_KEY ? 'key' : 'delta',
        timestamp: timestamp++,
        data: payload
      }));
      if (tag === TAG_KEY) needKey = false;
      setStatus('Live');
    } else if (tag === TAG_SEED) {
      createImageBitmap(new Blob([payload], { type: 'image/jpeg' })).then(function (bmp) {
        draw(bmp, bmp.width, bmp.height);
        bmp.close();
      }, function () {});
    }
  }

  function onText(text) {
    var m;
    try { m = JSON.parse(text); } catch (e) { return; }
    if (m.type === 'config') {
      setStatus('Live');
    } else if (m.type === 'input') {
      setInputBlocked(m.blocked === true, m.message);
    } else if (m.type === 'closed') {
      closedReason = m.reason || 'error';
      if (closedReason === 'exited') setStatus('Screen stopped');
      else if (closedReason === 'link') setStatus('Direct link lost');
      else setStatus('Stream error');
    }
  }

  function connect() {
    closedReason = '';
    // A new stream reports a blocked input again when it opens.
    setInputBlocked(false);
    setStatus('Connecting');
    var sock = new WebSocket('ws://' + location.host + '/ws');
    sock.binaryType = 'arraybuffer';
    sock.onmessage = function (ev) {
      if (typeof ev.data === 'string') onText(ev.data);
      else onBinary(new Uint8Array(ev.data));
    };
    sock.onclose = function (ev) {
      if (ws === sock) ws = null;
      resetDecoder();
      if (ev.code === 4001 || closedReason === 'link') {
        setStatus('Direct link lost');
        setTimeout(connect, 5000);
      } else if (!closedReason) {
        setStatus('Stream error');
      }
    };
    ws = sock;
  }

  function point(ev) {
    var r = canvas.getBoundingClientRect();
    var x = (ev.clientX - r.left) / r.width;
    var y = (ev.clientY - r.top) / r.height;
    return { x: Math.min(1, Math.max(0, x)), y: Math.min(1, Math.max(0, y)) };
  }

  function touch(type, ev) {
    var p = point(ev);
    send(IN_TOUCH, { type: type, x: p.x, y: p.y });
  }

  canvas.addEventListener('pointerdown', function (ev) {
    pointerDown = true;
    canvas.setPointerCapture(ev.pointerId);
    canvas.focus();
    touch('begin', ev);
    ev.preventDefault();
  });
  canvas.addEventListener('pointermove', function (ev) {
    if (pointerDown) touch('move', ev);
  });
  function pointerEnd(ev) {
    if (!pointerDown) return;
    pointerDown = false;
    touch('end', ev);
  }
  canvas.addEventListener('pointerup', pointerEnd);
  canvas.addEventListener('pointercancel', pointerEnd);

  function key(type, ev) {
    var usage = KEYS[ev.code];
    if (usage === undefined) return;
    ev.preventDefault();
    if (type === 'down' && ev.repeat) return;
    send(IN_KEY, { type: type, usage: usage });
  }
  window.addEventListener('keydown', function (ev) { key('down', ev); });
  window.addEventListener('keyup', function (ev) { key('up', ev); });

  homeBtn.addEventListener('click', function () {
    send(IN_BUTTON, { button: 'home' });
  });

  connect();
})();
