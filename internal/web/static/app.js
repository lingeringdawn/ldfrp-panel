/* 少量交互增强。
 *
 * 原则：JS 只做「锦上添花」，所有功能在不执行脚本时也必须可用——
 * 表单照常提交、链接照常跳转。 */

(function () {
    'use strict';

    // ---------- 表单提交防重复 ----------
    //
    // 提交后立刻禁用按钮。服务端有 CSRF 与幂等保护，但让用户看见
    // 「处理中…」能显著减少重复点击。
    document.addEventListener('submit', function (event) {
        var form = event.target;

        if (!(form instanceof HTMLFormElement) || form.dataset.busy === '1') {
            if (form instanceof HTMLFormElement) {
                event.preventDefault();
            }

            return;
        }

        form.dataset.busy = '1';

        var btn = form.querySelector('button[type="submit"]');

        if (btn) {
            btn.dataset.label = btn.textContent;
            btn.disabled = true;
            btn.textContent = '处理中…';
        }

        // 服务端校验失败时会重新渲染同一页，3 秒后恢复按钮避免卡死
        window.setTimeout(function () {
            form.dataset.busy = '';

            if (btn) {
                btn.disabled = false;

                if (btn.dataset.label) {
                    btn.textContent = btn.dataset.label;
                }
            }
        }, 3000);
    });

    // ---------- 危险操作二次确认 ----------
    document.addEventListener('click', function (event) {
        var el = event.target.closest('[data-confirm]');

        if (!el) {
            return;
        }

        if (!window.confirm(el.dataset.confirm)) {
            event.preventDefault();
            event.stopPropagation();
        }
    });

    // ---------- 复制到剪贴板 ----------
    document.addEventListener('click', function (event) {
        var el = event.target.closest('[data-copy]');

        if (!el) {
            return;
        }

        var text = el.dataset.copy || el.textContent || '';

        if (!navigator.clipboard) {
            return;
        }

        navigator.clipboard.writeText(text).then(function () {
            var old = el.textContent;
            el.textContent = '已复制';

            window.setTimeout(function () {
                el.textContent = old;
            }, 1200);
        });
    });
})();
