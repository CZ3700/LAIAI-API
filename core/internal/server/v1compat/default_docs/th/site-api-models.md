# ตรวจสอบโมเดลที่ใช้ได้

รายการขึ้นอยู่กับช่องทางที่เปิดใช้งาน โมเดลที่คีย์มีสิทธิ์ใช้ และระดับสิทธิ์ของบัญชี นำรหัสที่ได้ไปใส่ในฟิลด์ `model` ของคำขอ

### 1. OpenAI

```bash
curl "{{baseUrl}}/v1/models" \
  -H "Authorization: Bearer $API_KEY"
```

อ่านค่า `id` ของแต่ละรายการใน `data` หาก URL พื้นฐานลงท้ายด้วย `/v1` อยู่แล้ว ให้ต่อท้ายด้วย `/models` เท่านั้น Volcengine Ark ยังรองรับ `GET /api/v3/models`

```json
{
  "object": "list",
  "data": [
    {"id": "gpt-4o", "object": "model", "owned_by": "OpenAI"},
    {"id": "gemini-2.5-flash", "object": "model", "owned_by": "Google"}
  ]
}
```

### 2. Google Gemini

```bash
curl "{{baseUrl}}/v1beta/models" \
  -H "x-goog-api-key: $API_KEY" \
  -H "Content-Type: application/json"
```

ใช้ค่า `baseModelId` ของแต่ละรายการใน `models` หรือตัดคำนำหน้า `models/` ออกจากฟิลด์ `name` นอกจากนี้ยังเรียก `GET /v1/models` พร้อมส่วนหัว `x-goog-api-key` ได้

```json
{
  "models": [
    {
      "name": "models/gemini-2.5-flash",
      "baseModelId": "gemini-2.5-flash",
      "displayName": "Gemini 2.5 Flash",
      "supportedGenerationMethods": ["generateContent", "streamGenerateContent"]
    }
  ]
}
```
