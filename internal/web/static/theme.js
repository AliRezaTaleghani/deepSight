// Apply the saved theme before paint to avoid a flash.
(function () {
  try {
    var t = localStorage.getItem('deepsight.theme');
    if (t) document.documentElement.setAttribute('data-theme', t);
  } catch (e) { }
})();
  
