import { resolveContentLang } from '../../utils/language.ts';

const messages = {
  zh: {
    display: "显示币种",
    reference: "换算仅供参考。账务仍按美元记录，支付币种以订单为准。",
    payAmount: "支付金额",
    available: "可用余额", capture: "结算扣款", grant: "赠送入账", expire: "到期扣回",
  },
  'zh-TW': {
    display: "顯示幣別",
    reference: "換算僅供參考。帳務仍以美元記錄，付款幣別以訂單為準。",
    payAmount: "付款金額",
    available: "可用餘額", capture: "結算扣款", grant: "贈送入帳", expire: "到期扣回",
  },
  en: {
    display: "Display currency",
    reference: "Conversions are estimates. The ledger stays in USD. Each order shows the payment currency.",
    payAmount: "Payment amount",
    available: "Available balance", capture: "Usage charge", grant: "Credit grant", expire: "Expired credit",
  },
  es: {
    display: "Moneda de visualización",
    reference: "La conversión es orientativa. El registro contable se mantiene en USD. Cada pedido indica su moneda de pago.",
    payAmount: "Importe del pago",
    available: "Saldo disponible", capture: "Cargo por uso", grant: "Crédito otorgado", expire: "Crédito vencido",
  },
  pt: {
    display: "Moeda de exibição",
    reference: "A conversão é uma estimativa. Os registros ficam em USD. Cada pedido informa a moeda de pagamento.",
    payAmount: "Valor do pagamento",
    available: "Saldo disponível", capture: "Cobrança por uso", grant: "Crédito concedido", expire: "Crédito expirado",
  },
  ja: {
    display: "表示通貨",
    reference: "換算額は目安です。帳簿は米ドルで記録され、支払い通貨は注文ごとに表示されます。",
    payAmount: "支払額",
    available: "利用可能残高", capture: "利用料の精算", grant: "クレジット付与", expire: "クレジット失効",
  },
  ko: {
    display: "표시 통화",
    reference: "환산 금액은 참고용입니다. 장부는 USD로 기록되며 결제 통화는 주문별로 표시됩니다.",
    payAmount: "결제 금액",
    available: "사용 가능 잔액", capture: "사용 요금 정산", grant: "크레딧 지급", expire: "크레딧 만료",
  },
  th: {
    display: "สกุลเงินที่แสดง",
    reference: "ยอดแปลงเป็นเพียงค่าประมาณ บัญชียังคงบันทึกเป็น USD และแต่ละคำสั่งซื้อจะแสดงสกุลเงินที่ชำระ",
    payAmount: "ยอดชำระ",
    available: "ยอดที่ใช้ได้", capture: "ค่าบริการตามการใช้งาน", grant: "เครดิตที่ได้รับ", expire: "เครดิตหมดอายุ",
  },
  vi: {
    display: "Đơn vị tiền hiển thị",
    reference: "Giá trị quy đổi chỉ để tham khảo. Sổ cái vẫn ghi bằng USD. Mỗi đơn hàng ghi rõ loại tiền thanh toán.",
    payAmount: "Số tiền thanh toán",
    available: "Số dư khả dụng", capture: "Phí sử dụng", grant: "Tín dụng được tặng", expire: "Tín dụng hết hạn",
  },
};

export function currencyCopy(language: string) {
  const locale = resolveContentLang(language);
  return messages[locale as keyof typeof messages] ?? messages.en;
}
