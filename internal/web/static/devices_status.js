// 设备指令状态：就地更新，不刷新整页。
//
// 更新/卸载这类操作要等设备执行完，几秒到几十秒不等。
// 原来点完只弹一条顶部提示，之后什么都看不到；这里改成每 2 秒问一次，
// 把结果显示在对应那一行，全部结束后自动停止轮询。
//
// 同时刷新「在线」那一格：判断标准和下发指令用的是两回事，
// 只刷状态列会出现「状态说不在线、列表说在线」。
(function () {
    var cells = document.querySelectorAll('.cmd-state');
    if (cells.length === 0) { return; }

    var timer = null;
    var lastActive = 0;

    function label(action, status, message, uninstalled) {
        if (status === 'pending') { return '等待设备响应…'; }
        if (status === 'running') {
            if (action === 'update') { return '正在更新…'; }
            if (action === 'uninstall') { return '正在卸载…'; }
            return '正在重新绑定…';
        }
        if (status === 'success') {
            if (action === 'uninstall') { return '已卸载'; }
            return message || '新版本已就位，正在重启';
        }
        if (status === 'ready') { return message || '已重新连接'; }
        if (status === 'failed') { return '失败：' + (message || '未知原因'); }
        if (uninstalled) { return '已卸载'; }
        return '';
    }

    function cls(status) {
        if (status === 'failed') { return 'off'; }
        if (status === 'success' || status === 'ready') { return 'ok'; }
        return 'warn';
    }

    // setBusy 禁掉/放开这一行里的操作按钮。
    //
    // 不下发的重复点击只会让面板连发几条一样的指令，而设备那边
    // 正在跑的卸载也拦不住——看起来就是「点了没反应还能再点」。
    function setBusy(deviceID, busy) {
        var row = document.querySelector('tr[data-device="' + deviceID + '"]');
        if (!row) { return; }

        row.querySelectorAll('form[action$="/upgrade"] button, form[action$="/uninstall"] button,' +
            ' form[action$="/delete"] button, form[action$="/revoke"] button').forEach(function (btn) {
            btn.disabled = busy;
            btn.style.opacity = busy ? '0.45' : '';
            btn.style.cursor = busy ? 'not-allowed' : '';
        });
    }

    function setOnline(deviceID, online, controllable, uninstalled) {
        var cell = document.querySelector('[data-conn="' + deviceID + '"]');
        if (!cell) { return; }

        var pill;
        var text;

        if (uninstalled) {
            pill = 'off';
            text = '已卸载';
        } else if (online && controllable) {
            pill = 'ok';
            text = '在线';
        } else if (online) {
            // 心跳还在，但控制通道没接上：能看不能指挥
            pill = 'warn';
            text = '连接重建中';
        } else {
            pill = 'off';
            text = '离线';
        }

        cell.innerHTML = '';
        var span = document.createElement('span');
        span.className = 'pill ' + pill;
        span.textContent = text;
        cell.appendChild(span);
    }

    function render(items) {
        var byDevice = {};
        items.forEach(function (it) { byDevice[it.device_id] = it; });

        cells.forEach(function (cell) {
            var id = Number(cell.getAttribute('data-device'));
            var it = byDevice[id];

            if (!it) {
                cell.textContent = '';
                return;
            }

            var text = label(it.action, it.status, it.message, it.uninstalled);

            if (!text) {
                cell.textContent = '';
            } else {
                var span = document.createElement('span');
                span.className = 'pill ' + cls(it.status);
                span.style.fontSize = '11.5px';
                span.textContent = text;
                cell.textContent = '';
                cell.appendChild(span);
            }

            setBusy(id, !!it.busy);
            setOnline(id, !!it.online, !!it.controllable, !!it.uninstalled);
        });
    }

    function poll() {
        fetch('/devices/command-status', { credentials: 'same-origin' })
            .then(function (r) { return r.json(); })
            .then(function (data) {
                render(data.items || []);

                // 还有进行中的就继续问，都结束了就停下
                if ((data.active || 0) > 0) {
                    timer = setTimeout(poll, 2000);
                } else {
                    timer = null;
                }
            })
            .catch(function () {
                timer = setTimeout(poll, 5000);
            });
    }

    // 首次进来先问一次：页面刷新后可能正有操作在跑
    poll();

    // 点任何一个会下发指令的按钮，都立刻开始轮询
    document.addEventListener('click', function (event) {
        var btn = event.target.closest('button[type="submit"]');
        if (!btn || !btn.form) { return; }

        var action = btn.form.getAttribute('action') || '';
        if (!/\/(upgrade|uninstall|delete|revoke)$/.test(action)) { return; }

        if (timer === null) { timer = setTimeout(poll, 600); }
    });

    window.addEventListener('beforeunload', function () {
        if (timer) { clearTimeout(timer); }
    });
})();
