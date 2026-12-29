// Standalone originals keep their source language and URL. Only the navigation
// and the language note follow the site's explicit language preference.
(() => {
  const languages = {
    zh: ['简体中文', '切换语言', '主页', '模型中心', '接口文档', '关于我们', '正文为简体中文', '正文为英文'],
    'zh-TW': ['繁體中文', '切換語言', '主頁', '模型中心', '介面文件', '關於我們', '正文為簡體中文', '正文為英文'],
    en: ['English', 'Switch language', 'Home', 'Model Center', 'API Docs', 'About Us', 'Document in Simplified Chinese', 'Document in English'],
    es: ['Español', 'Cambiar idioma', 'Inicio', 'Centro de modelos', 'Documentación API', 'Nosotros', 'Documento en chino simplificado', 'Documento en inglés'],
    pt: ['Português', 'Mudar idioma', 'Início', 'Central de modelos', 'Documentação da API', 'Sobre nós', 'Documento em chinês simplificado', 'Documento em inglês'],
    ja: ['日本語', '言語を切り替え', 'ホーム', 'モデルセンター', 'API ドキュメント', '私たちについて', '本文は簡体字中国語です', '本文は英語です'],
    ko: ['한국어', '언어 변경', '홈', '모델 센터', 'API 문서', '소개', '본문은 중국어 간체입니다', '본문은 영어입니다'],
    th: ['ไทย', 'เปลี่ยนภาษา', 'หน้าแรก', 'ศูนย์โมเดล', 'เอกสาร API', 'เกี่ยวกับเรา', 'เอกสารเป็นภาษาจีนตัวย่อ', 'เอกสารเป็นภาษาอังกฤษ'],
    vi: ['Tiếng Việt', 'Đổi ngôn ngữ', 'Trang chủ', 'Trung tâm mô hình', 'Tài liệu API', 'Giới thiệu', 'Nội dung bằng tiếng Trung giản thể', 'Nội dung bằng tiếng Anh'],
  };
  const preference = 'laiai_user_language';
  const source = document.documentElement.lang === 'en' ? 'en' : 'zh';
  const header = document.querySelector('header');
  const links = header.querySelectorAll('nav a');
  const note = document.querySelector('.legal-language span');
  const select = document.createElement('select');
  for (const [code, [name]] of Object.entries(languages)) {
    const option = new Option(name, code);
    option.lang = code;
    select.add(option);
  }
  header.append(select);

  function render(value) {
    const lang = value === 'zhTW' ? 'zh-TW' : value;
    const code = Object.hasOwn(languages, lang) ? lang : source;
    const labels = languages[code];
    select.value = code;
    select.setAttribute('aria-label', labels[1]);
    header.lang = note.lang = code;
    links.forEach((link, index) => { link.textContent = labels[index + 2]; });
    note.textContent = labels[source === 'en' ? 7 : 6];
  }

  let stored;
  try { stored = localStorage.getItem(preference); } catch { /* Storage is optional. */ }
  render(stored);
  select.addEventListener('change', () => {
    render(select.value);
    try {
      localStorage.setItem(preference, select.value);
      localStorage.removeItem('i18nextLng');
    } catch { /* The open document can still switch languages. */ }
  });
  window.addEventListener('storage', event => {
    if (event.key === preference) render(event.newValue);
  });
})();
