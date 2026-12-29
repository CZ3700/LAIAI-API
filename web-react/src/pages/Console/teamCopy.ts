import { resolveContentLang } from '../../utils/language.ts';
import { managementDenied } from './teamInteraction.ts';
import { notificationCopy } from './notificationCopy.ts';

const messages = {
  zh: {
    members: "成员与组织",
    alerts: "通知",
    invite: "邀请成员",
    create: "新建组织",
    join: "加入团队",
    noAccount: "此邮箱尚未注册。",
    pending: "这位用户已有待处理的邀请。",
    sent: "已发出的邀请",
    alreadyJoined: "该用户已加入团队。",
    badCode: "加入码无效或已停用。",
    teamClosed: "该团队暂不接受加入。",
    teamFull: "团队成员已达上限。",
    notAllowed: "当前角色无权执行此操作。",
    missing: "记录已失效，请刷新后重试。",
    channelLimit: "私有渠道已达上限。",
    copyFailed: "复制失败，请重试。",
    models: "输入模型 ID，多个用逗号分隔。",
    nameRequired: "请输入有效的组织名称。",
    baseURL: "请输入供应商允许的 HTTPS 地址。",
    email: "请输入有效的邮箱地址。",
    keyRequired: "请输入 API 密钥。",
  },
  'zh-TW': {
    members: "成員與組織",
    alerts: "通知",
    invite: "邀請成員",
    create: "建立組織",
    join: "加入團隊",
    noAccount: "此信箱尚未註冊。",
    pending: "此使用者已有待處理的邀請。",
    sent: "已送出的邀請",
    alreadyJoined: "此使用者已加入團隊。",
    badCode: "加入碼無效或已停用。",
    teamClosed: "此團隊目前不接受加入。",
    teamFull: "團隊成員已達上限。",
    notAllowed: "目前角色無權執行此操作。",
    missing: "紀錄已失效，請重新整理後再試。",
    channelLimit: "私人渠道已達上限。",
    copyFailed: "複製失敗，請再試一次。",
    models: "輸入模型 ID，多個請以逗號分隔。",
    nameRequired: "請輸入有效的組織名稱。",
    baseURL: "請輸入供應商允許的 HTTPS 網址。",
    email: "請輸入有效的電子郵件地址。",
    keyRequired: "請輸入 API 金鑰。",
  },
  en: {
    members: "Members",
    alerts: "Alerts",
    invite: "Invite",
    create: "Create",
    join: "Join",
    noAccount: "No account uses this email.",
    pending: "An invitation is already pending for this user.",
    sent: "Sent invitations",
    alreadyJoined: "This user is already a member.",
    badCode: "The join code is invalid or disabled.",
    teamClosed: "This team is not accepting new members.",
    teamFull: "The team has reached its member limit.",
    notAllowed: "Your role does not allow this action.",
    missing: "This record is no longer available. Refresh and try again.",
    channelLimit: "The BYOK channel limit has been reached.",
    copyFailed: "Copy failed. Please try again.",
    models: "Enter model IDs separated by commas.",
    nameRequired: "Enter a valid organization name.",
    baseURL: "Enter an HTTPS URL allowed by the provider.",
    email: "Enter a valid email address.",
    keyRequired: "Enter an API key.",
  },
  es: {
    members: "Miembros",
    alerts: "Avisos",
    invite: "Invitar",
    create: "Crear",
    join: "Unirse",
    noAccount: "No hay ninguna cuenta con este correo.",
    pending: "Este usuario ya tiene una invitación pendiente.",
    sent: "Invitaciones enviadas",
    alreadyJoined: "Este usuario ya es miembro.",
    badCode: "El código no es válido o está desactivado.",
    teamClosed: "El equipo no admite nuevos miembros.",
    teamFull: "Se alcanzó el límite de miembros.",
    notAllowed: "Tu rol no permite esta acción.",
    missing: "Este registro ya no está disponible. Actualiza e inténtalo de nuevo.",
    channelLimit: "Se alcanzó el límite de canales BYOK.",
    copyFailed: "No se pudo copiar. Inténtalo de nuevo.",
    models: "Introduce los ID de modelo separados por comas.",
    nameRequired: "Introduce un nombre de organización válido.",
    baseURL: "Introduce una URL HTTPS permitida por el proveedor.",
    email: "Introduce un correo válido.",
    keyRequired: "Introduce una clave de API.",
  },
  pt: {
    members: "Membros",
    alerts: "Alertas",
    invite: "Convidar",
    create: "Criar",
    join: "Entrar",
    noAccount: "Não há conta com este e-mail.",
    pending: "Este usuário já tem um convite pendente.",
    sent: "Convites enviados",
    alreadyJoined: "Este usuário já faz parte da equipe.",
    badCode: "O código é inválido ou foi desativado.",
    teamClosed: "Esta equipe não aceita novos membros.",
    teamFull: "A equipe atingiu o limite de membros.",
    notAllowed: "Sua função não permite esta ação.",
    missing: "Este registro não está mais disponível. Atualize e tente novamente.",
    channelLimit: "O limite de canais BYOK foi atingido.",
    copyFailed: "Não foi possível copiar. Tente novamente.",
    models: "Separe os IDs dos modelos com vírgulas.",
    nameRequired: "Informe um nome válido para a organização.",
    baseURL: "Informe uma URL HTTPS permitida pelo provedor.",
    email: "Informe um e-mail válido.",
    keyRequired: "Informe uma chave de API.",
  },
  ja: {
    members: "メンバー",
    alerts: "通知",
    invite: "招待",
    create: "組織を作成",
    join: "参加",
    noAccount: "このメールアドレスのアカウントはありません。",
    pending: "このユーザーには承認待ちの招待があります。",
    sent: "送信済みの招待",
    alreadyJoined: "このユーザーはすでに参加しています。",
    badCode: "参加コードが正しくないか無効です。",
    teamClosed: "このチームは現在参加を受け付けていません。",
    teamFull: "メンバー数の上限に達しました。",
    notAllowed: "現在の権限ではこの操作はできません。",
    missing: "この項目は利用できません。再読み込みしてください。",
    channelLimit: "BYOK チャネル数の上限に達しました。",
    copyFailed: "コピーできませんでした。もう一度お試しください。",
    models: "モデル ID をカンマ区切りで入力してください。",
    nameRequired: "有効な組織名を入力してください。",
    baseURL: "プロバイダーが許可した HTTPS URL を入力してください。",
    email: "有効なメールアドレスを入力してください。",
    keyRequired: "API キーを入力してください。",
  },
  ko: {
    members: "구성원",
    alerts: "알림",
    invite: "초대",
    create: "조직 생성",
    join: "가입",
    noAccount: "이 이메일로 등록된 계정이 없습니다.",
    pending: "이 사용자는 이미 초대를 받았습니다.",
    sent: "보낸 초대",
    alreadyJoined: "이미 가입한 사용자입니다.",
    badCode: "가입 코드가 유효하지 않거나 비활성화되었습니다.",
    teamClosed: "지금은 이 팀에 가입할 수 없습니다.",
    teamFull: "팀 정원에 도달했습니다.",
    notAllowed: "현재 역할로는 이 작업을 수행할 수 없습니다.",
    missing: "이 항목은 더 이상 사용할 수 없습니다. 새로 고침 후 다시 시도하세요.",
    channelLimit: "BYOK 채널 수가 한도에 도달했습니다.",
    copyFailed: "복사하지 못했습니다. 다시 시도하세요.",
    models: "모델 ID를 쉼표로 구분해 입력하세요.",
    nameRequired: "올바른 조직 이름을 입력하세요.",
    baseURL: "제공업체에서 허용한 HTTPS URL을 입력하세요.",
    email: "올바른 이메일 주소를 입력하세요.",
    keyRequired: "API 키를 입력하세요.",
  },
  th: {
    members: "สมาชิก",
    alerts: "แจ้งเตือน",
    invite: "เชิญ",
    create: "สร้างทีม",
    join: "เข้าร่วม",
    noAccount: "ไม่พบบัญชีที่ใช้อีเมลนี้",
    pending: "ผู้ใช้นี้มีคำเชิญรอตอบรับอยู่แล้ว",
    sent: "คำเชิญที่ส่งแล้ว",
    alreadyJoined: "ผู้ใช้นี้เป็นสมาชิกแล้ว",
    badCode: "รหัสเข้าร่วมไม่ถูกต้องหรือถูกปิดใช้งาน",
    teamClosed: "ทีมนี้ไม่เปิดรับสมาชิกใหม่",
    teamFull: "สมาชิกในทีมเต็มแล้ว",
    notAllowed: "บทบาทของคุณไม่อนุญาตให้ดำเนินการนี้",
    missing: "รายการนี้ไม่พร้อมใช้งานแล้ว โปรดรีเฟรชแล้วลองอีกครั้ง",
    channelLimit: "ช่อง BYOK ครบจำนวนสูงสุดแล้ว",
    copyFailed: "คัดลอกไม่ได้ โปรดลองอีกครั้ง",
    models: "ป้อนรหัสโมเดลโดยคั่นด้วยจุลภาค",
    nameRequired: "ป้อนชื่อองค์กรที่ถูกต้อง",
    baseURL: "ป้อน URL แบบ HTTPS ที่ผู้ให้บริการอนุญาต",
    email: "ป้อนอีเมลที่ถูกต้อง",
    keyRequired: "ป้อนคีย์ API",
  },
  vi: {
    members: "Thành viên",
    alerts: "Thông báo",
    invite: "Mời",
    create: "Tạo nhóm",
    join: "Tham gia",
    noAccount: "Không có tài khoản dùng email này.",
    pending: "Người này đã có lời mời đang chờ.",
    sent: "Lời mời đã gửi",
    alreadyJoined: "Người này đã là thành viên.",
    badCode: "Mã tham gia không hợp lệ hoặc đã bị tắt.",
    teamClosed: "Nhóm này hiện không nhận thành viên mới.",
    teamFull: "Nhóm đã đạt giới hạn thành viên.",
    notAllowed: "Vai trò của bạn không cho phép thao tác này.",
    missing: "Mục này không còn khả dụng. Hãy tải lại và thử lại.",
    channelLimit: "Đã đạt giới hạn kênh BYOK.",
    copyFailed: "Sao chép thất bại. Hãy thử lại.",
    models: "Nhập các ID mô hình, phân cách bằng dấu phẩy.",
    nameRequired: "Nhập tên tổ chức hợp lệ.",
    baseURL: "Nhập URL HTTPS được nhà cung cấp cho phép.",
    email: "Nhập địa chỉ email hợp lệ.",
    keyRequired: "Nhập khóa API.",
  },
};

export function teamCopy(language: string) {
  const locale = resolveContentLang(language);
  return messages[locale as keyof typeof messages] ?? messages.en;
}

export function teamErrorText(language: string, reason: string, fallback: string) {
  const copy = teamCopy(language);
  const notices = notificationCopy(language);
  if (managementDenied(reason)) return copy.notAllowed;
  switch (reason) {
    case 'no account with this email': return copy.noAccount;
    case 'already a member': return copy.alreadyJoined;
    case 'an invitation for this user is already pending': return copy.pending;
    case 'member limit reached for this organization': return copy.teamFull;
    case 'invalid or disabled team join code': return copy.badCode;
    case 'this team does not allow public joining':
    case 'this team is no longer active':
    case 'organization is disabled': return copy.teamClosed;
    case 'invitation not found':
    case 'not a member':
    case 'channel not found':
    case 'organization not found': return copy.missing;
    case 'only a superadmin can grant the admin role':
    case 'cannot remove a superadmin or a peer admin': return copy.notAllowed;
    case 'invalid organization name':
    case 'name is required': return copy.nameRequired;
    case 'models list is required': return copy.models;
    case 'base_url is required for this provider':
    case 'base_url must be https': return copy.baseURL;
    case 'webhook_url must be a public https URL': return notices.invalidWebhook;
    case 'webhook_secret is required when a webhook_url is set': return notices.secretRequired;
    default:
      if (reason.startsWith('base_url rejected:')) return copy.baseURL;
      if (reason.startsWith('byok channel limit reached')) return copy.channelLimit;
      return fallback;
  }
}
