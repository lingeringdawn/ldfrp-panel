// 二次确认。
//
// 原来直接用 window.confirm：能问一句话，但只能回答「是 / 否」。
// 删除设备这件事有两个不同的意思——“只把记录去掉”和“连机器上的
// 程序一起卸掉”，这两个都得能选，不能塞进一个是非题。
//
// 所以自己做一个弹窗：标题、说明、若干选项按钮。
//
//   <form data-confirm="确定删除？">                      → 是 / 否
//   <form data-confirm="…" data-confirm-options="卸载并删除"> → 三个按钮
//
// 选项按钮提交时会在表单里塞一个同名的 hidden input，后端据此分派。
(function () {
    var overlay = null;

    function build() {
        overlay = document.createElement('div');
        overlay.className = 'confirm-overlay';
        overlay.hidden = true;
        overlay.innerHTML =
            '<div class="confirm-box" role="dialog" aria-modal="true">' +
            '  <p class="confirm-text"></p>' +
            '  <div class="confirm-actions"></div>' +
            '</div>';
        document.body.appendChild(overlay);

        return overlay;
    }

    function close() {
        if (overlay) {
            overlay.hidden = true;
        }
    }

    // ask 显示弹窗，返回一个 Promise<{value}>，取消时 value 为 null
    function ask(text, options) {
        if (!overlay) {
            build();
        }

        var actions = overlay.querySelector('.confirm-actions');
        var label = overlay.querySelector('.confirm-text');

        label.textContent = text;
        actions.innerHTML = '';

        return new Promise(function (resolve) {
            function addButton(text, value, cls) {
                var btn = document.createElement('button');

                btn.type = 'button';
                btn.className = 'btn ' + cls;
                btn.textContent = text;
                btn.addEventListener('click', function () {
                    close();
                    resolve(value);
                });

                actions.appendChild(btn);
            }

            addButton('取消', null, 'ghost');

            options.forEach(function (opt) {
                addButton(opt.label, opt.value, opt.cls || 'primary');
            });

            overlay.hidden = false;

            // 点背景关闭
            overlay.onclick = function (ev) {
                if (ev.target === overlay) {
                    close();
                    resolve(null);
                }
            };
        });
    }

    document.addEventListener('submit', function (event) {
        var form = event.target;

        if (!(form instanceof HTMLFormElement) || !form.dataset.confirm) {
            return;
        }

        // 已经确认过：放行
        if (form.dataset.confirmed === '1') {
            delete form.dataset.confirmed;

            return;
        }

        event.preventDefault();
        event.stopPropagation();

        var options = [{ label: '确定', value: 'yes', cls: 'primary' }];

        if (form.dataset.confirmOptions) {
            var extra = form.dataset.confirmOptions.split('|');

            options = extra.map(function (item, i) {
                return {
                    label: item,
                    value: i === 0 ? 'yes-uninstall' : 'yes',
                    cls: i === 0 ? 'danger' : 'primary'
                };
            });
        }

        ask(form.dataset.confirm, options).then(function (choice) {
            if (!choice) {
                return;
            }

            if (choice === 'yes-uninstall') {
                var field = document.createElement('input');

                field.type = 'hidden';
                field.name = 'uninstall';
                field.value = '1';
                form.appendChild(field);
            }

            form.dataset.confirmed = '1';
            form.requestSubmit();
        });
    });
})();
