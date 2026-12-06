/* 自定义下拉。
 *
 * 原生 select 展开后的列表由系统绘制，CSS 完全碰不到——深色主题下框体
 * 已经是深底浅字，点开却弹出一块纯白列表。只能自己画。
 *
 * 做法是把原生 select 藏起来，在原位放一个按钮 + 列表，选中时回写
 * selectedIndex 并派发 change。原生控件留在 DOM 里不删：
 *   - 表单提交照旧（它才是真正被提交的字段）
 *   - 外部脚本读 .value / 设 .disabled 照旧
 *   - 脚本没加载时它就是唯一可用的控件
 *
 * 列表每次打开时重建，因为别的脚本会改 option 的 disabled（比如按节点
 * 过滤隧道类型），缓存下来就会显示过期的可选项。 */

(function () {
    'use strict';

    // 同时只允许一个展开
    var open = null;

    function close() {
        if (!open) return;

        open.list.hidden = true;
        open = null;
    }

    document.addEventListener('click', function (e) {
        if (open && !open.root.contains(e.target)) close();
    });

    document.addEventListener('keydown', function (e) {
        if (e.key === 'Escape') close();
    });

    function build(sel) {
        if (sel.dataset.ldsel === '1') return;

        sel.dataset.ldsel = '1';

        var root = document.createElement('span');
        root.className = 'ldsel' + (sel.classList.contains('mini') ? ' mini' : '');

        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'ldsel-btn';
        btn.setAttribute('aria-haspopup', 'listbox');

        var list = document.createElement('ul');
        list.className = 'ldsel-list';
        list.hidden = true;
        list.setAttribute('role', 'listbox');

        // 藏起原生控件，但留在原位（表单提交靠它）
        sel.hidden = true;

        sel.parentNode.insertBefore(root, sel);
        root.appendChild(btn);
        root.appendChild(list);
        root.appendChild(sel);

        function syncLabel() {
            var o = sel.options[sel.selectedIndex];
            btn.textContent = o ? o.text : '';
        }

        function rebuild() {
            while (list.firstChild) list.removeChild(list.firstChild);

            Array.prototype.forEach.call(sel.options, function (o, idx) {
                var li = document.createElement('li');

                li.textContent = o.text;
                li.setAttribute('role', 'option');

                if (o.selected) li.setAttribute('aria-selected', 'true');

                if (o.disabled) {
                    li.setAttribute('aria-disabled', 'true');
                } else {
                    li.addEventListener('click', function () {
                        sel.selectedIndex = idx;

                        // 让依赖 onchange 的脚本（比如按类型切换字段）照常触发
                        sel.dispatchEvent(new Event('change', { bubbles: true }));

                        syncLabel();
                        close();
                    });
                }

                list.appendChild(li);
            });
        }

        btn.addEventListener('click', function (e) {
            e.stopPropagation();

            if (open && open.root === root) {
                close();

                return;
            }

            close();
            rebuild();
            list.hidden = false;
            open = { root: root, list: list };
        });

        // 外部脚本改完 value 后派发 change，按钮文字跟着更新
        sel.addEventListener('change', syncLabel);

        syncLabel();
    }

    Array.prototype.forEach.call(document.querySelectorAll('select'), build);
})();
