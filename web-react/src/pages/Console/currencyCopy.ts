import { resolveContentLang } from '../../utils/language.ts';

const messages = {
  zh: {
    display: "显示币种",
    reference: "换算仅供参考。账务仍按美元记录，支付币种以订单为准。",
    payAmount: "支付金额",
  },
  'zh-TW': {
    display: "顯示幣別",
    reference: "換算僅供參考。帳務仍以美元記錄，付款幣別以訂單為準。",
    payAmount: "付款金額",
  },
  en: {
    display: "Display currency",
    reference: "Conversions are estimates. The ledger stays in USD. Each order shows the payment currency.",
    payAmount: "Payment amount",
  },
  es: {
    display: "Moneda de visualización",
    reference: "La conversión es orientativa. El registro contable se mantiene en USD. Cada pedido indica su moneda de pago.",
    payAmount: "Importe del pago",
  },
  pt: {
    display: "Moeda de exibição",
    reference: "A conversão é uma estimativa. Os registros ficam em USD. Cada pedido informa a moeda de pagamento.",
    payAmount: "Valor do pagamento",
  },
  ja: {
    display: "表示通貨",
    reference: "換算額は目安です。帳簿は米ドルで記録され、支払い通貨は注文ごとに表示されます。",
    payAmount: "支払額",
  },
  ko: {
    display: "표시 통화",
    reference: "환산 금액은 참고용입니다. 장부는 USD로 기록되며 결제 통화는 주문별로 표시됩니다.",
    payAmount: "결제 금액",
  },
  th: {
    display: "สกุลเงินที่แสดง",
    reference: "ยอดแปลงเป็นเพียงค่าประมาณ บัญชียังคงบันทึกเป็น USD และแต่ละคำสั่งซื้อจะแสดงสกุลเงินที่ชำระ",
    payAmount: "ยอดชำระ",
  },
  vi: {
    display: "Đơn vị tiền hiển thị",
    reference: "Giá trị quy đổi chỉ để tham khảo. Sổ cái vẫn ghi bằng USD. Mỗi đơn hàng ghi rõ loại tiền thanh toán.",
    payAmount: "Số tiền thanh toán",
  },
};

export function currencyCopy(language: string) {
  const locale = resolveContentLang(language);
  return messages[locale as keyof typeof messages] ?? messages.en;
}
