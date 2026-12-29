import { useTranslation } from 'react-i18next';
import { resolveContentLang } from '../../utils/language';

const zh = {
  nav: {
    home: '主页', models: '模型中心', docs: '接口文档', partners: '生态合作',
    about: '关于我们', contact: '联系我们', login: '登录', register: '注册', dashboard: '进入控制台',
    searchTrigger: '搜索模型', searchPlaceholder: '搜索模型名称、ID 或厂商',
    themeSwitchTitle: '切换明暗主题', menu: '打开导航菜单', navigation: '主导航',
  },
  footer: { tagline: 'AI 模型中转站', terms: '服务条款', privacy: '隐私政策' },
  home: {
    headline: ['一个接口', '调用', '多种模型'], greeting: '你好！',
    filter: '模型类型', other: '其他厂商', terms: '实际费用以分组和计费规则为准。',
    rate: { input: '输入', output: '输出', request: '次', image: '张', second: '秒', tokens: '百万 Token', details: '查看计费规则' },
    pause: '暂停动画', play: '继续动画',
    search: '搜索模型或厂商',
    directory: '模型与价格', all: '全部', price: '基础价',
    start: '接入你的第一个模型',
    steps: [
      ['创建 API 密钥', '在控制台设置可用分组、额度与有效期。'],
      ['确认模型权限', '使用密钥查询可调用的模型 ID。'],
      ['模型请求示例', '选择可用的模型，在本地运行示例后查看调用日志。'],
    ],
    logs: '查看日志',
    env: '先在本机环境变量 LAIAI_API_KEY 中设置密钥。', docs: '查看接口文档',
    model: '选择模型', apiDetails: '模型 API 详情', copy: '复制代码', copied: '已复制', failed: '复制失败，请手动选择',
    try: '查看匹配的模型', provider: '查看厂商模型', example: '接入示例',
  },
};
const tw: typeof zh = {
  nav: {
    home: '主頁', models: '模型中心', docs: '介面文件', partners: '生態合作',
    about: '關於我們', contact: '聯絡我們', login: '登入', register: '註冊', dashboard: '進入控制台',
    searchTrigger: '搜尋模型', searchPlaceholder: '搜尋模型名稱、ID 或廠商',
    themeSwitchTitle: '切換明暗主題', menu: '開啟導覽選單', navigation: '主導覽',
  },
  footer: { tagline: 'AI 模型中轉站', terms: '服務條款', privacy: '隱私權政策' },
  home: {
    headline: ['一個介面', '呼叫', '多種模型'], greeting: '你好！',
    filter: '模型類型', other: '其他廠商', terms: '實際費用以群組和計費規則為準。',
    rate: { input: '輸入', output: '輸出', request: '次', image: '張', second: '秒', tokens: '百萬 Token', details: '查看計費規則' },
    pause: '暫停動畫', play: '繼續動畫',
    search: '搜尋模型或廠商',
    directory: '模型與價格', all: '全部', price: '基礎價',
    start: '接入你的第一個模型',
    steps: [
      ['建立 API 金鑰', '在控制台設定可用群組、額度與有效期限。'],
      ['確認模型權限', '使用金鑰查詢可呼叫的模型 ID。'],
      ['模型請求範例', '選擇可用的模型，在本機執行範例後查看呼叫紀錄。'],
    ],
    logs: '查看紀錄',
    env: '先在本機環境變數 LAIAI_API_KEY 中設定金鑰。', docs: '查看介面文件',
    model: '選擇模型', apiDetails: '模型 API 詳情', copy: '複製程式碼', copied: '已複製', failed: '複製失敗，請手動選擇',
    try: '查看符合的模型', provider: '查看廠商模型', example: '接入範例',
  },
};
const en: typeof zh = {
  nav: {
    home: 'Home', models: 'Model Center', docs: 'API Docs', partners: 'Partners',
    about: 'About Us', contact: 'Contact', login: 'Sign in', register: 'Sign up', dashboard: 'Open Console',
    searchTrigger: 'Find a model', searchPlaceholder: 'Search by model, ID or provider',
    themeSwitchTitle: 'Switch theme', menu: 'Open navigation', navigation: 'Primary navigation',
  },
  footer: { tagline: 'AI model gateway', terms: 'Terms', privacy: 'Privacy' },
  home: {
    headline: ['One API.', 'Every', 'model.'], greeting: 'Hello!',
    filter: 'Model type', other: 'Other providers', terms: 'Actual charges depend on your group and billing rules.',
    rate: { input: 'Input', output: 'Output', request: 'request', image: 'image', second: 'second', tokens: '1M tokens', details: 'View pricing rules' },
    pause: 'Pause animation', play: 'Resume animation',
    search: 'Search models and providers',
    directory: 'Models & pricing', all: 'All', price: 'Base rate',
    start: 'Make your first API call',
    steps: [
      ['Create an API key', 'Choose a group, spending limit and expiration date.'],
      ['Check your access', 'List the model IDs available to your key.'],
      ['Example request', 'Choose a model you can access, run the example locally and check your logs.'],
    ],
    logs: 'View logs',
    env: 'Set LAIAI_API_KEY in your local environment first.', docs: 'Read API docs',
    model: 'Choose a model', apiDetails: 'Model API details', copy: 'Copy code', copied: 'Copied', failed: 'Copy failed. Select manually.',
    try: 'Browse matching models', provider: 'View provider models', example: 'Example',
  },
};
const es: typeof zh = {
  nav: {
    home: 'Inicio', models: 'Centro de modelos', docs: 'Documentación API', partners: 'Colaboraciones',
    about: 'Nosotros', contact: 'Contacto', login: 'Iniciar sesión', register: 'Registrarse', dashboard: 'Abrir consola',
    searchTrigger: 'Buscar modelos', searchPlaceholder: 'Busca por modelo, ID o proveedor',
    themeSwitchTitle: 'Cambiar tema', menu: 'Abrir menú', navigation: 'Navegación principal',
  },
  footer: { tagline: 'Pasarela de modelos de IA', terms: 'Condiciones de uso', privacy: 'Privacidad' },
  home: {
    headline: ['Una API.', 'Todos los', 'modelos.'], greeting: '¡Hola!',
    filter: 'Tipo de modelo', other: 'Otros proveedores', terms: 'El coste final depende del grupo y las reglas de facturación.',
    rate: { input: 'Entrada', output: 'Salida', request: 'solicitud', image: 'imagen', second: 'segundo', tokens: '1 M de tokens', details: 'Ver tarifas' },
    pause: 'Pausar animación', play: 'Reanudar animación',
    search: 'Buscar modelos o proveedores',
    directory: 'Modelos y precios', all: 'Todos', price: 'Tarifa base',
    start: 'Tu primera llamada a la API',
    steps: [
      ['Crear una clave API', 'Elige un grupo, un límite de gasto y una fecha de caducidad.'],
      ['Comprobar el acceso', 'Consulta los identificadores de los modelos disponibles para tu clave.'],
      ['Ejemplo de solicitud', 'Elige un modelo disponible, ejecuta el ejemplo en tu equipo y revisa los registros.'],
    ],
    logs: 'Ver registros', env: 'Define la variable de entorno LAIAI_API_KEY con tu clave.', docs: 'Ver documentación',
    model: 'Elegir un modelo', apiDetails: 'API del modelo', copy: 'Copiar código', copied: 'Copiado', failed: 'No se pudo copiar. Selecciona el texto.',
    try: 'Ver coincidencias', provider: 'Ver modelos del proveedor', example: 'Ejemplo',
  },
};
const pt: typeof zh = {
  nav: {
    home: 'Início', models: 'Central de modelos', docs: 'Documentação da API', partners: 'Parcerias',
    about: 'Sobre nós', contact: 'Contato', login: 'Entrar', register: 'Criar conta', dashboard: 'Abrir console',
    searchTrigger: 'Buscar modelos', searchPlaceholder: 'Busque por modelo, ID ou provedor',
    themeSwitchTitle: 'Alternar tema', menu: 'Abrir menu', navigation: 'Navegação principal',
  },
  footer: { tagline: 'Gateway de modelos de IA', terms: 'Termos de uso', privacy: 'Privacidade' },
  home: {
    headline: ['Uma API.', 'Todos os', 'modelos.'], greeting: 'Olá!',
    filter: 'Tipo de modelo', other: 'Outros provedores', terms: 'O valor final depende do grupo e das regras de cobrança.',
    rate: { input: 'Entrada', output: 'Saída', request: 'solicitação', image: 'imagem', second: 'segundo', tokens: '1 mi de tokens', details: 'Ver tarifas' },
    pause: 'Pausar animação', play: 'Retomar animação',
    search: 'Buscar modelos ou provedores',
    directory: 'Modelos e preços', all: 'Todos', price: 'Tarifa base',
    start: 'Sua primeira chamada à API',
    steps: [
      ['Criar chave de API', 'Escolha o grupo, o limite de gastos e a data de validade.'],
      ['Verificar o acesso', 'Consulte os IDs dos modelos disponíveis para a sua chave.'],
      ['Exemplo de solicitação', 'Escolha um modelo disponível, execute o exemplo localmente e confira os registros.'],
    ],
    logs: 'Ver registros', env: 'Defina a variável de ambiente LAIAI_API_KEY com sua chave.', docs: 'Ver documentação',
    model: 'Escolher um modelo', apiDetails: 'API do modelo', copy: 'Copiar código', copied: 'Copiado', failed: 'Não foi possível copiar. Selecione o texto.',
    try: 'Ver resultados', provider: 'Ver modelos do provedor', example: 'Exemplo',
  },
};
const ja: typeof zh = {
  nav: {
    home: 'ホーム', models: 'モデルセンター', docs: 'API ドキュメント', partners: 'パートナー',
    about: '私たちについて', contact: 'お問い合わせ', login: 'ログイン', register: '新規登録', dashboard: 'コンソールを開く',
    searchTrigger: 'モデルを検索', searchPlaceholder: 'モデル名、ID、提供元で検索',
    themeSwitchTitle: 'テーマを切り替え', menu: 'メニューを開く', navigation: 'メインナビゲーション',
  },
  footer: { tagline: 'AI モデルゲートウェイ', terms: '利用規約', privacy: 'プライバシーポリシー' },
  home: {
    headline: ['ひとつのAPIで', '全モデル', 'へ。'], greeting: 'こんにちは！',
    filter: 'モデルの種類', other: 'その他の提供元', terms: '実際の料金はグループと課金ルールによって異なります。',
    rate: { input: '入力', output: '出力', request: '回', image: '枚', second: '秒', tokens: '100万トークン', details: '料金の詳細' },
    pause: 'アニメーションを一時停止', play: 'アニメーションを再開',
    search: 'モデルや提供元を検索',
    directory: 'モデルと料金', all: 'すべて', price: '基本料金',
    start: 'はじめての API 呼び出し',
    steps: [
      ['API キーを作成', 'コンソールでグループ、利用上限、有効期限を設定します。'],
      ['利用できるモデルを確認', 'このキーで使えるモデルの ID を取得します。'],
      ['モデルの呼び出し例', '利用できるモデルを選び、手元でサンプルを実行してログを確認します。'],
    ],
    logs: 'ログを見る', env: '環境変数 LAIAI_API_KEY にキーを設定してください。', docs: 'ドキュメントを読む',
    model: 'モデルを選択', apiDetails: 'モデル API の詳細', copy: 'コードをコピー', copied: 'コピーしました', failed: 'コピーできませんでした。手動で選択してください。',
    try: '検索結果を見る', provider: '提供元のモデルを見る', example: '実行例',
  },
};
const ko: typeof zh = {
  nav: {
    home: '홈', models: '모델 센터', docs: 'API 문서', partners: '파트너십',
    about: '소개', contact: '문의', login: '로그인', register: '회원가입', dashboard: '콘솔 열기',
    searchTrigger: '모델 검색', searchPlaceholder: '모델 이름, ID 또는 제공업체로 검색',
    themeSwitchTitle: '테마 전환', menu: '메뉴 열기', navigation: '기본 탐색',
  },
  footer: { tagline: 'AI 모델 게이트웨이', terms: '이용약관', privacy: '개인정보 처리방침' },
  home: {
    headline: ['하나의 API로', '모든', '모델을.'], greeting: '안녕하세요!',
    filter: '모델 유형', other: '기타 제공업체', terms: '실제 요금은 그룹 및 과금 정책에 따라 달라집니다.',
    rate: { input: '입력', output: '출력', request: '요청', image: '장', second: '초', tokens: '100만 토큰', details: '요금 안내' },
    pause: '애니메이션 일시 정지', play: '애니메이션 재생',
    search: '모델 또는 제공업체 검색',
    directory: '모델 및 요금', all: '전체', price: '기본 요금',
    start: '첫 API 호출하기',
    steps: [
      ['API 키 만들기', '콘솔에서 그룹, 지출 한도, 만료일을 설정하세요.'],
      ['접근 권한 확인', '이 키로 호출할 수 있는 모델 ID를 조회하세요.'],
      ['모델 요청 예시', '사용 가능한 모델을 선택하고 로컬에서 예제를 실행한 뒤 로그를 확인하세요.'],
    ],
    logs: '로그 보기', env: '먼저 환경 변수 LAIAI_API_KEY에 키를 설정하세요.', docs: 'API 문서 보기',
    model: '모델 선택', apiDetails: '모델 API 상세 정보', copy: '코드 복사', copied: '복사됨', failed: '복사하지 못했습니다. 직접 선택하세요.',
    try: '검색 결과 보기', provider: '제공업체의 모델 보기', example: '사용 예시',
  },
};
const th: typeof zh = {
  nav: {
    home: 'หน้าแรก', models: 'ศูนย์โมเดล', docs: 'เอกสาร API', partners: 'พันธมิตร',
    about: 'เกี่ยวกับเรา', contact: 'ติดต่อเรา', login: 'เข้าสู่ระบบ', register: 'สมัครสมาชิก', dashboard: 'เปิดคอนโซล',
    searchTrigger: 'ค้นหาโมเดล', searchPlaceholder: 'ค้นหาด้วยชื่อโมเดล ID หรือผู้ให้บริการ',
    themeSwitchTitle: 'เปลี่ยนธีม', menu: 'เปิดเมนู', navigation: 'เมนูหลัก',
  },
  footer: { tagline: 'เกตเวย์โมเดล AI', terms: 'ข้อกำหนดการใช้งาน', privacy: 'นโยบายความเป็นส่วนตัว' },
  home: {
    headline: ['API เดียว', 'เชื่อมต่อ', 'ทุกโมเดล'], greeting: 'สวัสดี!',
    filter: 'ประเภทโมเดล', other: 'ผู้ให้บริการอื่น', terms: 'ค่าใช้จ่ายจริงขึ้นอยู่กับกลุ่มและเงื่อนไขการคิดค่าบริการ',
    rate: { input: 'ขาเข้า', output: 'ขาออก', request: 'คำขอ', image: 'ภาพ', second: 'วินาที', tokens: '1 ล้านโทเคน', details: 'ดูอัตราค่าบริการ' },
    pause: 'หยุดภาพเคลื่อนไหวชั่วคราว', play: 'เล่นภาพเคลื่อนไหวต่อ',
    search: 'ค้นหาโมเดลหรือผู้ให้บริการ',
    directory: 'โมเดลและราคา', all: 'ทั้งหมด', price: 'ราคาพื้นฐาน',
    start: 'เรียกใช้ API ครั้งแรก',
    steps: [
      ['สร้างคีย์ API', 'เลือกกลุ่ม กำหนดวงเงินและวันหมดอายุในคอนโซล'],
      ['ตรวจสอบสิทธิ์', 'ดูรายการ ID ของโมเดลที่เรียกใช้ได้ด้วยคีย์นี้'],
      ['ตัวอย่างคำขอ', 'เลือกโมเดลที่ใช้ได้ เรียกใช้โค้ดตัวอย่างในเครื่อง แล้วตรวจสอบบันทึก'],
    ],
    logs: 'ดูบันทึก', env: 'ตั้งค่าคีย์ในตัวแปรสภาพแวดล้อม LAIAI_API_KEY ก่อน', docs: 'อ่านเอกสาร API',
    model: 'เลือกโมเดล', apiDetails: 'รายละเอียด API ของโมเดล', copy: 'คัดลอกโค้ด', copied: 'คัดลอกแล้ว', failed: 'คัดลอกไม่สำเร็จ โปรดเลือกข้อความเอง',
    try: 'ดูผลการค้นหา', provider: 'ดูโมเดลของผู้ให้บริการ', example: 'ตัวอย่าง',
  },
};
const vi: typeof zh = {
  nav: {
    home: 'Trang chủ', models: 'Trung tâm mô hình', docs: 'Tài liệu API', partners: 'Đối tác',
    about: 'Giới thiệu', contact: 'Liên hệ', login: 'Đăng nhập', register: 'Đăng ký', dashboard: 'Mở bảng điều khiển',
    searchTrigger: 'Tìm mô hình', searchPlaceholder: 'Tìm theo tên, ID hoặc nhà cung cấp',
    themeSwitchTitle: 'Đổi giao diện', menu: 'Mở trình đơn', navigation: 'Điều hướng chính',
  },
  footer: { tagline: 'Cổng kết nối mô hình AI', terms: 'Điều khoản sử dụng', privacy: 'Quyền riêng tư' },
  home: {
    headline: ['Một API.', 'Mọi', 'mô hình.'], greeting: 'Xin chào!',
    filter: 'Loại mô hình', other: 'Nhà cung cấp khác', terms: 'Chi phí thực tế tùy thuộc vào nhóm và quy tắc tính phí.',
    rate: { input: 'Đầu vào', output: 'Đầu ra', request: 'yêu cầu', image: 'ảnh', second: 'giây', tokens: '1 triệu token', details: 'Xem cách tính phí' },
    pause: 'Tạm dừng hoạt ảnh', play: 'Tiếp tục hoạt ảnh',
    search: 'Tìm mô hình hoặc nhà cung cấp',
    directory: 'Mô hình và giá', all: 'Tất cả', price: 'Giá cơ bản',
    start: 'Gọi API lần đầu',
    steps: [
      ['Tạo khóa API', 'Chọn nhóm, hạn mức chi tiêu và ngày hết hạn trong bảng điều khiển.'],
      ['Kiểm tra quyền truy cập', 'Xem ID của các mô hình mà khóa của bạn có thể gọi.'],
      ['Ví dụ gọi mô hình', 'Chọn mô hình bạn có quyền sử dụng, chạy mã mẫu trên máy rồi kiểm tra nhật ký.'],
    ],
    logs: 'Xem nhật ký', env: 'Đặt khóa vào biến môi trường LAIAI_API_KEY trước khi chạy.', docs: 'Đọc tài liệu API',
    model: 'Chọn mô hình', apiDetails: 'Chi tiết API của mô hình', copy: 'Sao chép mã', copied: 'Đã sao chép', failed: 'Không thể sao chép. Hãy chọn văn bản thủ công.',
    try: 'Xem kết quả', provider: 'Xem mô hình của nhà cung cấp', example: 'Ví dụ',
  },
};
export const portalCopy: Record<string, typeof zh> = { zh, 'zh-TW': tw, en, es, pt, ja, ko, th, vi };

export function usePortalCraftCopy() {
  const { i18n } = useTranslation();
  const lang = resolveContentLang(i18n.language);
  return { lang, isEn: lang === 'en', copy: portalCopy[lang] || en };
}
