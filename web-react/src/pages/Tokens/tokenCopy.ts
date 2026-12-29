import { resolveContentLang } from '../../utils/language.ts';

// “throughput” ranks by request success rate, then by median latency (relay/policy.go).
const copy = {
  zh: {
    policy: '路由策略', order: '默认权重', latency: '低延迟优先', throughput: '成功率优先',
    expires: '到期时间', never: '永不过期', future: '请选择晚于当前时间的日期和时间。', tpm: '每分钟令牌数上限',
    haLabel: 'HA 日志标记', haDesc: '仅标记使用记录。故障切换由渠道策略决定。',
  },
  'zh-TW': {
    policy: '路由策略', order: '預設權重', latency: '低延遲優先', throughput: '成功率優先',
    expires: '到期時間', never: '永不過期', future: '請選擇晚於目前時間的日期和時間。', tpm: '每分鐘權杖數上限',
    haLabel: 'HA 記錄標記', haDesc: '僅標記使用記錄。故障切換由通道策略決定。',
  },
  en: {
    policy: 'Routing policy', order: 'Default weighting', latency: 'Lower latency', throughput: 'Higher success rate',
    expires: 'Expires', never: 'No expiry', future: 'Choose a future date and time.', tpm: 'Maximum tokens per minute',
    haLabel: 'HA log tag', haDesc: 'Tags usage logs only. Channel policy controls failover.',
  },
  es: {
    policy: 'Política de rutas', order: 'Ponderación predeterminada', latency: 'Menor latencia', throughput: 'Mayor tasa de éxito',
    expires: 'Vencimiento', never: 'Sin vencimiento', future: 'Elige una fecha y hora futuras.', tpm: 'Máximo de tokens por minuto',
    haLabel: 'Etiqueta HA', haDesc: 'Solo etiqueta los registros de uso. La política del canal controla la conmutación por error.',
  },
  pt: {
    policy: 'Política de roteamento', order: 'Ponderação padrão', latency: 'Menor latência', throughput: 'Maior taxa de sucesso',
    expires: 'Expiração', never: 'Sem expiração', future: 'Escolha uma data e hora futuras.', tpm: 'Máximo de tokens por minuto',
    haLabel: 'Marcação HA', haDesc: 'Apenas marca os registros de uso. A política do canal controla a troca em caso de falha.',
  },
  ja: {
    policy: 'ルーティング方針', order: '既定の重み付け', latency: '低遅延を優先', throughput: '成功率を優先',
    expires: '有効期限', never: '期限なし', future: '現在より後の日時を選んでください。', tpm: '1 分あたりの最大トークン数',
    haLabel: 'HA ログタグ', haDesc: '利用ログにタグを付けます。障害時の切り替えはチャネル設定に従います。',
  },
  ko: {
    policy: '라우팅 정책', order: '기본 가중치', latency: '낮은 지연 시간 우선', throughput: '높은 성공률 우선',
    expires: '만료 일시', never: '만료 없음', future: '현재보다 나중인 날짜와 시간을 선택하세요.', tpm: '분당 최대 토큰 수',
    haLabel: 'HA 로그 태그', haDesc: '사용 기록에만 태그를 추가합니다. 장애 조치는 채널 정책을 따릅니다.',
  },
  th: {
    policy: 'นโยบายการกำหนดเส้นทาง', order: 'น้ำหนักเริ่มต้น', latency: 'เน้นเวลาแฝงต่ำ', throughput: 'เน้นอัตราความสำเร็จสูง',
    expires: 'วันหมดอายุ', never: 'ไม่หมดอายุ', future: 'โปรดเลือกวันและเวลาในอนาคต', tpm: 'จำนวนโทเคนสูงสุดต่อนาที',
    haLabel: 'แท็ก HA ในบันทึก', haDesc: 'ใช้ติดแท็กบันทึกการใช้งานเท่านั้น การสลับเมื่อเกิดข้อผิดพลาดเป็นไปตามนโยบายช่องทาง',
  },
  vi: {
    policy: 'Chính sách định tuyến', order: 'Trọng số mặc định', latency: 'Ưu tiên độ trễ thấp', throughput: 'Ưu tiên tỷ lệ thành công cao',
    expires: 'Ngày hết hạn', never: 'Không hết hạn', future: 'Chọn ngày và giờ trong tương lai.', tpm: 'Số token tối đa mỗi phút',
    haLabel: 'Nhãn HA trong nhật ký', haDesc: 'Chỉ gắn nhãn nhật ký sử dụng. Chính sách kênh quyết định việc chuyển đổi khi gặp lỗi.',
  },
};

export function tokenCopy(language: string) {
  const locale = resolveContentLang(language);
  return copy[locale as keyof typeof copy] ?? copy.en;
}
