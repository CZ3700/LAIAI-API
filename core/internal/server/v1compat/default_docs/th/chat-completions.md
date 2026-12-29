# การสนทนาและการตอบกลับ

เรียก `GET /v1/models` แล้วเลือกโมเดลแชทที่ใช้ได้ แทนที่ `gpt-4o` ในตัวอย่างด้วยรหัสโมเดลที่เลือก และเก็บคีย์ไว้ในตัวแปรสภาพแวดล้อม `API_KEY`

### 1. Chat Completions

`POST /v1/chat/completions`

| พารามิเตอร์ | ชนิด | การใช้งาน |
| :--- | :--- | :--- |
| `model` | `string` | รหัสโมเดล (จำเป็น) |
| `messages` | `array` | ประวัติข้อความเรียงตามเวลา (จำเป็น) |
| `stream` | `boolean` | ตั้งเป็น `true` เพื่อรับเหตุการณ์แบบ SSE ค่าเริ่มต้นคือ `false` |
| `temperature` | `number` | ค่าความสุ่มระหว่าง 0 ถึง 2 ค่าสูงขึ้นทำให้คำตอบหลากหลายขึ้น |
| `max_tokens` | `integer` | จำนวนโทเคนสูงสุดที่โมเดลสร้างได้ |
| `tools` | `array` | เครื่องมือที่โมเดลเรียกใช้ได้ |

```bash
curl "{{baseUrl}}/v1/chat/completions" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gpt-4o",
    "messages": [
      {"role": "user", "content": "อธิบายว่า API คืออะไรในหนึ่งประโยค"}
    ],
    "stream": false
  }'
```

### 2. Responses API

หากไคลเอนต์ใช้รูปแบบ Responses อยู่แล้ว ให้ส่ง `input` ไปยัง `POST /v1/responses` การคิดค่าบริการ โควตา และการบันทึกการใช้งานยังคงมีผลตามเดิม

```json
{
  "model": "gpt-4o",
  "input": [
    {"role": "user", "content": "สวัสดี"}
  ],
  "stream": false
}
```
