'use strict';
(function () {
  var API = '/api/v1';
  var PAGE_SIZE = 10;
  var HOUR_PX = 48;
  var DEFAULT_FROM = 8, DEFAULT_TO = 20;
  var TZ = 'Asia/Bangkok'; // the tz field is read-only; the server default is the same

  var state = { page: 1, total: 0, room: null, bookings: [], cancelTarget: null };

  function $(id) { return document.getElementById(id); }

  // el builds a node; every string goes through textContent, never innerHTML.
  function el(tag, props, children) {
    var n = document.createElement(tag);
    Object.keys(props || {}).forEach(function (k) {
      if (k === 'text') n.textContent = props[k];
      else if (k === 'class') n.className = props[k];
      else n.setAttribute(k, props[k]);
    });
    (children || []).forEach(function (c) { n.appendChild(c); });
    return n;
  }

  // ---- toasts -------------------------------------------------------------
  function toast(msg, ok) {
    var t = el('div', { 'class': 'toast' + (ok ? ' ok' : ''), text: msg });
    $('toasts').appendChild(t);
    setTimeout(function () { t.remove(); }, ok ? 3000 : 7000);
  }

  // ---- API ----------------------------------------------------------------
  function ApiError(status, problem) {
    this.status = status;
    this.problem = problem || {};
  }

  function api(method, path, body) {
    var opts = { method: method, headers: { Accept: 'application/json' } };
    if (body !== undefined) {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(body);
    }
    return fetch(API + path, opts).then(function (res) {
      var ct = res.headers.get('Content-Type') || '';
      var isJSON = ct.indexOf('json') !== -1;
      var parsed = isJSON ? res.json().catch(function () { return null; }) : Promise.resolve(null);
      return parsed.then(function (data) {
        if (!res.ok) throw new ApiError(res.status, data);
        return data;
      });
    });
  }

  function messageFor(err) {
    if (!(err instanceof ApiError)) return 'เชื่อมต่อเซิร์ฟเวอร์ไม่ได้ ตรวจสอบเครือข่ายแล้วลองใหม่';
    var p = err.problem, type = p.type || '';
    if (type.indexOf('/problems/booking-conflict') !== -1) return 'ช่วงเวลานี้มีคนจองแล้ว';
    if (type.indexOf('/problems/booking-ended') !== -1) return 'การจองนี้สิ้นสุดแล้ว ยกเลิกไม่ได้';
    if (type.indexOf('/problems/booker-mismatch') !== -1) return 'ชื่อผู้จองไม่ตรงกับการจองนี้';
    if (type.indexOf('/problems/room-name-taken') !== -1) return 'มีห้องชื่อนี้อยู่แล้ว';
    if (type.indexOf('/problems/busy') !== -1 || err.status === 503) return 'ระบบไม่ว่าง ลองใหม่';
    if (err.status === 404) return 'ไม่พบข้อมูลที่ต้องการ';
    if (err.status === 413) return 'ข้อมูลที่ส่งใหญ่เกินไป';
    if (err.status === 422) {
      var lines = (p.errors || []).map(function (e) { return e.field + ': ' + e.message; });
      if (lines.length) return 'ข้อมูลไม่ถูกต้อง\n' + lines.join('\n');
      return 'ข้อมูลไม่ถูกต้อง' + (p.detail ? ': ' + p.detail : '');
    }
    if (err.status === 400) return 'คำขอไม่ถูกต้อง' + (p.detail ? ': ' + p.detail : '');
    if (err.status === 403) return 'ไม่มีสิทธิ์ทำรายการนี้';
    return 'เกิดข้อผิดพลาด (' + err.status + ')';
  }

  function fail(err) { toast(messageFor(err), false); }

  // ---- time helpers (generic over IANA zones through Intl) ----------------
  var fmtCache = {};
  function partsIn(ms, tz) {
    var f = fmtCache[tz] || (fmtCache[tz] = new Intl.DateTimeFormat('en-CA', {
      timeZone: tz, hourCycle: 'h23', year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', second: '2-digit'
    }));
    var o = {};
    f.formatToParts(new Date(ms)).forEach(function (p) { o[p.type] = parseInt(p.value, 10); });
    return o;
  }

  // zoneOffsetMin returns the UTC offset (minutes) of tz at instant ms.
  function zoneOffsetMin(ms, tz) {
    var p = partsIn(ms, tz);
    var asUTC = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second);
    return Math.round((asUTC - Math.floor(ms / 1000) * 1000) / 60000);
  }

  // wallToInstant converts a wall-clock date (YYYY-MM-DD) + time (HH:MM) in tz to epoch ms.
  function wallToInstant(date, time, tz) {
    var d = date.split('-').map(Number), t = time.split(':').map(Number);
    var guess = Date.UTC(d[0], d[1] - 1, d[2], t[0], t[1]);
    var ms = guess - zoneOffsetMin(guess, tz) * 60000;
    ms = guess - zoneOffsetMin(ms, tz) * 60000; // second pass settles DST edges
    return ms;
  }

  function pad(n) { return (n < 10 ? '0' : '') + n; }

  // rfc3339 formats instant ms with the explicit offset of tz, e.g. 2026-12-01T09:00:00+07:00.
  function rfc3339(ms, tz) {
    var off = zoneOffsetMin(ms, tz), p = partsIn(ms, tz);
    var sign = off < 0 ? '-' : '+', a = Math.abs(off);
    return p.year + '-' + pad(p.month) + '-' + pad(p.day) + 'T' + pad(p.hour) + ':' + pad(p.minute) +
      ':00' + sign + pad(Math.floor(a / 60)) + ':' + pad(a % 60);
  }

  function todayIn(tz) {
    var p = partsIn(Date.now(), tz);
    return p.year + '-' + pad(p.month) + '-' + pad(p.day);
  }

  function hhmm(ms, tz) {
    var p = partsIn(ms, tz);
    return pad(p.hour) + ':' + pad(p.minute);
  }

  // ---- rooms --------------------------------------------------------------
  function loadRooms() {
    return api('GET', '/rooms?page=' + state.page + '&page_size=' + PAGE_SIZE).then(function (res) {
      state.total = res.page.total;
      var list = $('room-list');
      list.replaceChildren();
      if (!res.data.length) list.appendChild(el('li', { 'class': 'empty', text: 'ยังไม่มีห้อง' }));
      res.data.forEach(function (r) {
        var b = el('button', { type: 'button', 'data-id': String(r.id) }, [
          el('span', { text: r.name }),
          el('span', { 'class': 'muted', text: r.capacity + ' ที่นั่ง' })
        ]);
        if (state.room && state.room.id === r.id) b.setAttribute('aria-current', 'true');
        b.addEventListener('click', function () { selectRoom(r); });
        list.appendChild(el('li', {}, [b]));
      });
      var pages = Math.max(1, Math.ceil(state.total / PAGE_SIZE));
      $('rooms-page').textContent = 'หน้า ' + state.page + '/' + pages;
      $('rooms-prev').disabled = state.page <= 1;
      $('rooms-next').disabled = state.page >= pages;
    }).catch(fail);
  }

  function selectRoom(r) {
    state.room = r;
    $('room-panel').hidden = false;
    $('room-title').textContent = r.name + ' (' + r.capacity + ' ที่นั่ง)';
    var d = $('day-date').value || todayIn(TZ);
    $('day-date').value = d;
    var bf = $('booking-form');
    if (!bf.elements.date.value) bf.elements.date.value = d;
    Array.prototype.forEach.call($('room-list').querySelectorAll('button'), function (b) {
      if (b.getAttribute('data-id') === String(r.id)) b.setAttribute('aria-current', 'true');
      else b.removeAttribute('aria-current');
    });
    loadDay();
  }

  // ---- day view -----------------------------------------------------------
  function loadDay() {
    if (!state.room) return Promise.resolve();
    var date = $('day-date').value;
    if (!date) return Promise.resolve();
    var q = '?date=' + encodeURIComponent(date) + '&tz=' + encodeURIComponent(TZ) +
      '&include_cancelled=' + ($('include-cancelled').checked ? 'true' : 'false');
    var roomId = state.room.id;
    return api('GET', '/rooms/' + encodeURIComponent(roomId) + '/bookings' + q).then(function (res) {
      if (!state.room || state.room.id !== roomId) return; // user switched rooms meanwhile
      state.bookings = res.data;
      renderDay(date, res);
    }).catch(fail);
  }

  function renderDay(date, res) {
    var dayStart = wallToInstant(date, '00:00', TZ);
    var dayEnd = wallToInstant(nextDate(date), '00:00', TZ);
    var items = res.data.map(function (b) {
      var s = Date.parse(b.start_time), e = Date.parse(b.end_time);
      var cs = Math.max(s, dayStart), ce = Math.min(e, dayEnd);
      return {
        b: b, s: s, e: e,
        from: (cs - dayStart) / 3600000, to: (ce - dayStart) / 3600000,
        outside: s < dayStart || e > dayEnd
      };
    });

    var from = DEFAULT_FROM, to = DEFAULT_TO;
    items.forEach(function (i) {
      from = Math.min(from, Math.floor(i.from));
      to = Math.max(to, Math.ceil(i.to));
    });

    var tl = $('timeline');
    tl.replaceChildren();
    tl.style.height = ((to - from) * HOUR_PX) + 'px';
    for (var h = from; h < to; h++) {
      var line = el('div', { 'class': 'hour', text: pad(h) + ':00' });
      line.style.top = ((h - from) * HOUR_PX) + 'px';
      tl.appendChild(line);
    }
    items.forEach(function (i) {
      var cancelled = i.b.status === 'cancelled';
      var blk = el('div', {
        'class': 'block' + (cancelled ? ' cancelled' : '') + (i.outside ? ' outside' : ''),
        text: hhmm(i.s, TZ) + '-' + hhmm(i.e, TZ) + ' ' + i.b.booker_name
      });
      blk.style.top = ((i.from - from) * HOUR_PX) + 'px';
      blk.style.height = Math.max(18, (i.to - i.from) * HOUR_PX - 2) + 'px';
      tl.appendChild(blk);
    });

    var list = $('booking-list');
    list.replaceChildren();
    if (!items.length) list.appendChild(el('li', { 'class': 'empty', text: 'ไม่มีการจองในวันนี้' }));
    items.forEach(function (i) {
      var b = i.b, cancelled = b.status === 'cancelled';
      var label = el('span', {}, [
        el('span', { 'class': 'name', text: b.booker_name }),
        el('span', { text: '  ' + hhmm(i.s, TZ) + '-' + hhmm(i.e, TZ) + (i.outside ? ' (ข้ามวัน)' : '') })
      ]);
      if (cancelled) label.appendChild(el('span', { 'class': 'tag', text: 'ยกเลิกแล้ว' }));
      var li = el('li', { 'class': cancelled ? 'cancelled' : '' }, [label]);
      if (!cancelled) {
        var btn = el('button', { type: 'button', 'class': 'btn small', text: 'ยกเลิก' });
        btn.addEventListener('click', function () { openCancel(b); });
        li.appendChild(btn);
      }
      list.appendChild(li);
    });
    if (res.truncated) list.appendChild(el('li', { 'class': 'empty', text: 'แสดงบางส่วน (มีรายการมากเกินไป)' }));
  }

  function nextDate(date) {
    var d = date.split('-').map(Number);
    var n = new Date(Date.UTC(d[0], d[1] - 1, d[2] + 1));
    return n.getUTCFullYear() + '-' + pad(n.getUTCMonth() + 1) + '-' + pad(n.getUTCDate());
  }

  // ---- booking form -------------------------------------------------------
  function onBook(ev) {
    ev.preventDefault();
    if (!state.room) return;
    var f = ev.target.elements;
    var s = wallToInstant(f.date.value, f.start.value, TZ);
    var e = wallToInstant(f.date.value, f.end.value, TZ);
    var mins = (e - s) / 60000;
    // Hints only; the server is the source of truth and re-validates everything.
    if (mins <= 0) return toast('เวลาสิ้นสุดต้องหลังเวลาเริ่ม', false);
    if (mins < 15) return toast('จองอย่างน้อย 15 นาที', false);
    if (mins > 240) return toast('จองได้ไม่เกิน 4 ชั่วโมง', false);
    if (s < Date.now()) return toast('ห้ามจองย้อนหลัง', false);

    var btn = ev.target.querySelector('button[type=submit]');
    btn.disabled = true;
    api('POST', '/rooms/' + encodeURIComponent(state.room.id) + '/bookings', {
      booker_name: f.booker_name.value.trim(),
      start_time: rfc3339(s, TZ),
      end_time: rfc3339(e, TZ)
    }).then(function () {
      toast('จองสำเร็จ', true);
      $('day-date').value = f.date.value;
      return loadDay();
    }).catch(fail).then(function () { btn.disabled = false; });
  }

  // ---- cancel dialog ------------------------------------------------------
  function openCancel(b) {
    state.cancelTarget = b;
    $('cancel-info').textContent = b.booker_name + ' ' + hhmm(Date.parse(b.start_time), TZ) + '-' + hhmm(Date.parse(b.end_time), TZ);
    $('cancel-name').value = '';
    setCancelError('');
    $('cancel-dialog').showModal();
    $('cancel-name').focus();
  }

  function setCancelError(msg) {
    var p = $('cancel-error');
    p.textContent = msg;
    p.hidden = !msg;
  }

  // fixableInDialog: errors the user can correct by retyping the name.
  function fixableInDialog(err) {
    if (!(err instanceof ApiError)) return false;
    var type = (err.problem && err.problem.type) || '';
    return err.status === 403 || err.status === 422 || type.indexOf('/problems/booker-mismatch') !== -1;
  }

  function onCancel(ev) {
    ev.preventDefault();
    var b = state.cancelTarget;
    if (!b) return;
    var name = $('cancel-name').value.trim();
    if (!name) return;
    setCancelError('');
    api('POST', '/bookings/' + encodeURIComponent(b.id) + '/cancellation', { booker_name: name }).then(function () {
      $('cancel-dialog').close();
      toast('ยกเลิกการจองแล้ว', true);
      return loadDay();
    }).catch(function (err) {
      if (fixableInDialog(err)) {
        setCancelError(messageFor(err));
        $('cancel-name').focus();
        $('cancel-name').select();
        return;
      }
      $('cancel-dialog').close();
      fail(err);
    });
  }

  // ---- create room --------------------------------------------------------
  function onCreateRoom(ev) {
    ev.preventDefault();
    var f = ev.target.elements;
    var cap = parseInt(f.capacity.value, 10);
    api('POST', '/rooms', { name: f.name.value.trim(), capacity: cap }).then(function () {
      toast('สร้างห้องแล้ว', true);
      ev.target.reset();
      return loadRooms();
    }).catch(fail);
  }

  // ---- init ---------------------------------------------------------------
  $('room-form').addEventListener('submit', onCreateRoom);
  $('booking-form').addEventListener('submit', onBook);
  $('cancel-form').addEventListener('submit', onCancel);
  $('cancel-name').addEventListener('input', function () { setCancelError(''); });
  $('cancel-close').addEventListener('click', function () { $('cancel-dialog').close(); });
  $('day-date').addEventListener('change', function () {
    $('booking-form').elements.date.value = $('day-date').value;
    loadDay();
  });
  $('include-cancelled').addEventListener('change', loadDay);
  $('rooms-prev').addEventListener('click', function () { state.page--; loadRooms(); });
  $('rooms-next').addEventListener('click', function () { state.page++; loadRooms(); });
  $('day-date').value = todayIn(TZ);
  loadRooms();
})();
