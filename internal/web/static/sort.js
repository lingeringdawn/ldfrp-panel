/* 列表排序。
 *
 * 点表头切换升序 / 降序。纯前端：列表都是全量渲染，没有分页，
 * 所以不需要来回请求服务端。
 *
 * 两个约定：
 *   table[data-sortable]  标在需要排序的表上
 *   tr[data-sub]          展开行（编辑表单、隧道子表），跟着主行一起移动
 *
 * 展开行必须跟着走，否则点一次表头，编辑表单就和它对不上了。 */

(function () {
    'use strict';

    function groupsOf(tbody) {
        var groups = [];
        var cur = null;

        for (var i = 0; i < tbody.rows.length; i++) {
            var tr = tbody.rows[i];

            if (tr.hasAttribute('data-sub')) {
                if (cur) cur.sub.push(tr);
                continue;
            }

            cur = { main: tr, sub: [] };
            groups.push(cur);
        }

        return groups;
    }

    // 单元格的排序值。默认取文本；td[data-sort] 优先，
    // 给「不到一分钟」这类相对时间用——按文本排会乱。
    function valueOf(td) {
        if (!td) return '';

        if (td.hasAttribute('data-sort')) return td.getAttribute('data-sort');

        return td.textContent.replace(/\s+/g, ' ').trim();
    }

    function compare(a, b) {
        var na = parseFloat(a);
        var nb = parseFloat(b);

        // 两边都能当数字就按数字排，否则按中文习惯比较字符串
        if (!isNaN(na) && !isNaN(nb) && /^-?[\d.]+$/.test(a.trim()) && /^-?[\d.]+$/.test(b.trim())) {
            return na - nb;
        }

        return String(a).localeCompare(String(b), 'zh-Hans-CN');
    }

    function sortBy(table, idx, asc) {
        var tbody = table.tBodies[0];
        if (!tbody) return;

        var all = groupsOf(tbody);

        // 单元格数量不够的行（比如跨列的空行）不参与排序，放最后
        var sortable = [];
        var rest = [];

        for (var i = 0; i < all.length; i++) {
            if (all[i].main.cells.length > idx) sortable.push(all[i]);
            else rest.push(all[i]);
        }

        sortable.sort(function (g1, g2) {
            var v = compare(valueOf(g1.main.cells[idx]), valueOf(g2.main.cells[idx]));
            return asc ? v : -v;
        });

        sortable.concat(rest).forEach(function (g) {
            tbody.appendChild(g.main);
            g.sub.forEach(function (s) { tbody.appendChild(s); });
        });
    }

    document.querySelectorAll('table[data-sortable]').forEach(function (table) {
        var head = table.tHead;
        if (!head || !head.rows.length) return;

        var cells = Array.prototype.slice.call(head.rows[0].cells);

        cells.forEach(function (th, idx) {
            // 空表头（操作列）和明确标了 no-sort 的不参与
            if (th.hasAttribute('data-no-sort')) return;
            if (!th.textContent.trim()) return;

            th.classList.add('sortable');
            th.addEventListener('click', function () {
                var asc = !th.classList.contains('sort-asc');

                cells.forEach(function (c) {
                    c.classList.remove('sort-asc', 'sort-desc');
                });
                th.classList.add(asc ? 'sort-asc' : 'sort-desc');

                sortBy(table, idx, asc);
            });
        });
    });
})();
