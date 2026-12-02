# Tài khoản & Ví API

Phần này bao gồm **các API truy vấn số dư trực tiếp bằng API Key (`sk-xxx`)** (không cần đăng nhập) và **các API quản lý tài khoản/ví bằng JWT token trên bảng điều khiển**.

---

## 1. Truy vấn số dư trực tiếp bằng API Key (`sk-xxx`)

### 1.1 Truy vấn hạn mức Token hiện tại (Token Balance)
* **Đường dẫn**: `/v1/balance`
* **Phương thức**: `GET`
* **Header**: `Authorization: Bearer sk-your_token`
* **Ví dụ phản hồi**:
```json
{
  "success": true,
  "remain_balance": 985.42,
  "used_balance": 14.58,
  "unlimited_quota": false
}
```
*Lưu ý: Khi token được đặt là hạn mức không giới hạn, `remain_balance` trả về `-1` và `unlimited_quota` là `true`.*

### 1.2 Truy vấn tổng số dư tài khoản người dùng (User Balance)
* **Đường dẫn**: `/v1/user/balance`
* **Phương thức**: `GET`
* **Header**: `Authorization: Bearer sk-your_token`
* **Ví dụ phản hồi**:
```json
{
  "success": true,
  "remain_balance": 500.00,
  "used_balance": 24.50,
  "unlimited_quota": false
}
```

---

## 2. Quản lý Tài khoản & Ví qua JWT (`Authorization: Bearer <JWT>`)

### 2.1 Lấy Hồ sơ Người dùng
* **Điểm cuối**: `/api/v1/user/profile` (`GET`)

### 2.2 Lấy Số dư Ví và Thống kê
* **Điểm cuối**: `/api/v1/user/wallet` (`GET`)

### 2.3 Lấy Hồ sơ Nạp tiền
* **Điểm cuối**: `/api/v1/user/recharge_records` (`GET`)

### 2.4 Chuyển Hoa hồng Giới thiệu
* **Điểm cuối**: `/api/v1/user/affiliate/transfer` (`POST`)
