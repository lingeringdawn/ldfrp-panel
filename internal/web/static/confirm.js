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
//
// 拦的是 click 而不是 submit：submit 那条路要用一个「已确认」的标志
// 跳过自己，而那个标志一旦残留（提交没真正跳转、网络错误、后端报错），
// 下次点同一个按钮就会既不弹窗也不提交——看起来就是按钮坏了。
// 拦 click 之后每次点都重新走一遍，没有需要维护的状态。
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

    // ask 显示弹窗，resolve 出选中的值，取消时为 null
    function ask(text, options) {
        if (!overlay || !overlay.parentNode) {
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

            // 点背景也能取消
            overlay.onclick = function (ev) {
                if (ev.target === overlay) {
                    close();
                    resolve(null);
                }
            };
        });
    }

    // submitForm 直接提交表单。
    //
    // 不用 requestSubmit：它会把 submit 事件再发一遍，绕一圈又回到
    // 这里的判断逻辑。form.submit() 不发事件，一次到位。
    function submitForm(form) {
        HTMLFormElement.prototype.submit.call(form);
    }

    document.addEventListener('click', function (event) {
        var btn = event.target.closest('button[type="submit"]');

        if (!btn) {
            return;
        }

        var form = btn.form;

        if (!form || !form.dataset.confirm) {
            return;
        }

        // 已经在我们手里了，别再让浏览器自己提交一次
        event.preventDefault();
        event.stopPropagation();

        // 清掉上一次留下的选择：选过「卸载并删除」之后那个 hidden input
        // 会一直挂在表单里，下次选「仅删除记录」还是会把 uninstall=1 带上。
        var stale = form.querySelector('input[name="uninstall"]');

        if (stale) {
            stale.remove();
        }

        var options = [{ label: '确定', value: 'yes', cls: 'primary' }];

        if (form.dataset.confirmOptions) {
            options = form.dataset.confirmOptions.split('|').map(function (item, i) {
                return {
                    label: item,
                    value: i === 0 ? 'yes-uninstall' : 'yes',
                    cls: i === 0 ? 'danger' : 'primary',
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

            submitForm(form);
        }).catch(function () {
            // 弹窗这条路出了任何问题都退回直接提交：
            // 用户点的是删除，最差也该把记录删掉，而不是毫无反应。
            submitForm(form);
        });
    });
})();
