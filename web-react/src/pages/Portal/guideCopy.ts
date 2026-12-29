export type GuideTopic = 'access' | 'format' | 'rate' | 'trace';
type Guide = { title: string } & Record<GuideTopic, [question: string, answer: string]>;

export const guides: Record<string, Guide> = {
  zh: {
    title: '接入常见问题',
    access: ['我的密钥能调用哪些模型？', '用准备接入的密钥请求 GET /v1/models。调用时，请填写返回列表中的模型 ID。'],
    format: ['不同模型可以用同一个接口吗？', '请求路径和参数取决于模型类型和协议。切换模型时，先核对示例里的路径、必填字段和返回格式。'],
    rate: ['怎样比较不同模型的费用？', '先看计费单位。文本模型通常分别计算输入和输出，图像或视频可能按张、秒或次计费。再核对所在分组的价格。'],
    trace: ['请求失败后，在哪里排查？', '在调用日志中按模型和时间找到这次请求，查看状态和错误信息。如果需要协助，请保留请求 ID，切勿分享密钥。'],
  },
  'zh-TW': {
    title: '串接常見問題',
    access: ['我的金鑰可以呼叫哪些模型？', '使用要串接的金鑰請求 GET /v1/models。呼叫時，請填入回傳清單中的模型 ID。'],
    format: ['不同模型可以用同一個介面嗎？', '請求路徑和參數取決於模型類型與協定。切換模型時，請先核對範例中的路徑、必填欄位和回傳格式。'],
    rate: ['如何比較不同模型的費用？', '先看計費單位。文本模型通常分別計算輸入與輸出，圖片或影片可能按張、秒或次計費。再核對所屬群組的價格。'],
    trace: ['請求失敗時要去哪裡查？', '在呼叫記錄中依模型和時間找到該筆請求，查看狀態與錯誤訊息。如需協助，請保留請求 ID，切勿分享金鑰。'],
  },
  en: {
    title: 'Common questions',
    access: ['Which models can I use with my key?', 'Call GET /v1/models with the key you plan to use. Copy the model ID from the response into your request.'],
    format: ['Can I use the same endpoint for every model?', 'The path and parameters depend on the model type and protocol. When switching models, check the path, required fields and response format.'],
    rate: ['How do I compare prices?', 'Check the billing unit first. LLMs usually charge separately for input and output. Image and video models may bill per image, second or request. Then check the rate for your group.'],
    trace: ['Where can I investigate a failed request?', 'Find the model and time in your logs to see the status and error message. If you need help, keep the request ID handy and never share your key.'],
  },
  es: {
    title: 'Preguntas frecuentes',
    access: ['¿Qué modelos puedo usar con mi clave?', 'Consulta GET /v1/models con la clave que vas a usar. Copia el ID del modelo de la respuesta en tu solicitud.'],
    format: ['¿Todos los modelos usan el mismo endpoint?', 'La ruta y los parámetros dependen del tipo de modelo y del protocolo. Al cambiar de modelo, revisa la ruta, los campos obligatorios y el formato de respuesta.'],
    rate: ['¿Cómo comparo los precios?', 'Comprueba la unidad de facturación. En los modelos de texto, la entrada y la salida suelen cobrarse por separado. En imagen y vídeo, el precio puede ser por imagen, segundo o solicitud. Revisa la tarifa de tu grupo.'],
    trace: ['¿Dónde puedo revisar una solicitud fallida?', 'Busca el modelo y la hora en los registros para ver el estado y el mensaje de error. Si necesitas ayuda, guarda el ID de la solicitud y nunca compartas tu clave.'],
  },
  pt: {
    title: 'Perguntas frequentes',
    access: ['Quais modelos posso usar com a minha chave?', 'Consulte GET /v1/models com a chave que pretende usar. Copie o ID do modelo da resposta para a sua solicitação.'],
    format: ['Todos os modelos usam o mesmo endpoint?', 'A rota e os parâmetros dependem do tipo de modelo e do protocolo. Ao trocar de modelo, confira a rota, os campos obrigatórios e o formato da resposta.'],
    rate: ['Como comparar os preços?', 'Verifique a unidade de cobrança. Nos modelos de texto, a entrada e a saída costumam ser cobradas separadamente. Para imagens e vídeos, o valor pode ser por imagem, segundo ou solicitação. Confira a tarifa do seu grupo.'],
    trace: ['Como investigar uma solicitação que falhou?', 'Busque o modelo e o horário nos registros para conferir o status e a mensagem de erro. Se precisar de ajuda, guarde o ID da solicitação e nunca compartilhe a chave.'],
  },
  ja: {
    title: 'よくある質問',
    access: ['このキーで使えるモデルを確認するには？', '使用するキーで GET /v1/models を呼び出します。リクエストには返された一覧のモデル ID を指定してください。'],
    format: ['すべてのモデルで同じエンドポイントを使えますか？', 'パスとパラメーターはモデルの種類とプロトコルによって異なります。切り替える際はパス、必須項目、レスポンス形式を確認してください。'],
    rate: ['モデルごとの料金を比較するには？', 'まず課金単位を確認します。テキストモデルは通常、入力と出力で別料金です。画像や動画は枚数、秒数、リクエスト数に応じた料金の場合があります。所属グループの単価も確認してください。'],
    trace: ['リクエストが失敗したときは？', 'ログでモデルと時刻を絞り込み、ステータスとエラー内容を確認します。お問い合わせにはリクエスト ID をお控えください。キーは共有しないでください。'],
  },
  ko: {
    title: '자주 묻는 질문',
    access: ['내 키로 어떤 모델을 사용할 수 있나요?', '사용할 키로 GET /v1/models 를 호출하세요. 응답 목록에 있는 모델 ID를 요청에 입력하면 됩니다.'],
    format: ['모든 모델에 같은 엔드포인트를 쓸 수 있나요?', '모델 유형과 프로토콜에 따라 경로와 매개변수가 달라집니다. 모델을 바꿀 때 경로, 필수 필드, 응답 형식을 확인하세요.'],
    rate: ['모델별 요금은 어떻게 비교하나요?', '먼저 과금 단위를 확인하세요. 텍스트 모델은 보통 입력과 출력에 따로 요금이 부과됩니다. 이미지와 동영상은 장, 초 또는 요청 단위로 과금될 수 있습니다. 소속 그룹의 단가도 확인하세요.'],
    trace: ['요청이 실패하면 어디에서 확인할 수 있나요?', '로그에서 모델과 시간으로 요청을 찾아 상태와 오류 메시지를 확인하세요. 도움이 필요할 때는 요청 ID를 기록해 두고 키는 공유하지 마세요.'],
  },
  th: {
    title: 'คำถามที่พบบ่อย',
    access: ['คีย์ของฉันใช้กับโมเดลใดได้บ้าง', 'ใช้คีย์ที่ต้องการเรียก GET /v1/models แล้วนำ ID ของโมเดลจากรายการที่ได้ไปใช้ในคำขอ'],
    format: ['ทุกโมเดลใช้ปลายทางเดียวกันได้ไหม', 'เส้นทางและพารามิเตอร์ขึ้นอยู่กับประเภทโมเดลและโปรโตคอล เมื่อเปลี่ยนโมเดล ให้ตรวจสอบเส้นทาง ฟิลด์ที่ต้องระบุ และรูปแบบการตอบกลับ'],
    rate: ['เปรียบเทียบราคาของแต่ละโมเดลได้อย่างไร', 'ดูหน่วยคิดค่าบริการก่อน โดยทั่วไปโมเดลข้อความจะแยกราคาข้อมูลเข้าและออก ส่วนรูปภาพและวิดีโออาจคิดต่อภาพ ต่อวินาที หรือต่อคำขอ จากนั้นตรวจสอบอัตราของกลุ่มคุณ'],
    trace: ['ถ้าคำขอล้มเหลว ตรวจสอบได้ที่ไหน', 'ค้นหาคำขอในบันทึกตามโมเดลและเวลาเพื่อดูสถานะและข้อความผิดพลาด หากต้องการความช่วยเหลือ ให้เก็บ ID คำขอไว้และอย่าเปิดเผยคีย์'],
  },
  vi: {
    title: 'Câu hỏi thường gặp',
    access: ['Khóa của tôi dùng được với những mô hình nào?', 'Dùng khóa bạn định sử dụng để gọi GET /v1/models. Sao chép ID mô hình từ danh sách trả về vào yêu cầu của bạn.'],
    format: ['Mọi mô hình có dùng chung một điểm cuối không?', 'Đường dẫn và tham số tùy thuộc vào loại mô hình và giao thức. Khi đổi mô hình, hãy kiểm tra đường dẫn, các trường bắt buộc và định dạng phản hồi.'],
    rate: ['Làm sao để so sánh chi phí?', 'Trước tiên, hãy xem đơn vị tính phí. Mô hình văn bản thường tính riêng đầu vào và đầu ra. Hình ảnh và video có thể tính theo ảnh, giây hoặc yêu cầu. Sau đó kiểm tra giá của nhóm bạn.'],
    trace: ['Tôi có thể kiểm tra yêu cầu bị lỗi ở đâu?', 'Tìm yêu cầu trong nhật ký theo mô hình và thời gian để xem trạng thái và thông báo lỗi. Nếu cần trợ giúp, hãy lưu ID yêu cầu và đừng chia sẻ khóa.'],
  },
};
