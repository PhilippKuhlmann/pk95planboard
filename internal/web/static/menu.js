// PK95 PlanBoard: the third stage of the sidebar on wide screens, before the first paint (like
// ui/theme.js does for the collapsed sidebar). 'pb-menu-icons' = only icons; the old setting of
// 0.1.x ('pb-menu': offen | symbole | aus) is taken over once.
(function () {
  try {
    var old = localStorage.getItem('pb-menu');
    if (old) {
      if (old === 'symbole') localStorage.setItem('pb-menu-icons', '1');
      if (old === 'aus') {
        localStorage.setItem('menu-eingeklappt', '1');
        document.documentElement.classList.add('pk-menu-collapsed');
      }
      localStorage.removeItem('pb-menu');
    }
    if (localStorage.getItem('pb-menu-icons') === '1') document.documentElement.classList.add('pb-menu-icons');
  } catch (e) { /* locked storage: the full sidebar */ }
})();
