# アカウントとウォレット API

本セクションには、**API キー (`sk-xxx`) で直接残高を照会するエンドポイント**（ログイン不要）と、**コンソール JWT トークンでアカウントとウォレットを管理するエンドポイント**が含まれます。

---

## 1. API キーによる残高照会（ログイン不要）

### 1.1 現在のトークン残高照会 (Token Balance)
* **パス**: `/v1/balance`
* **メソッド**: `GET`
* **ヘッダー**: `Authorization: Bearer sk-your_token`
* **レスポンス例**:
```json
{
  "success": true,
  "remain_balance": 985.42,
  "used_balance": 14.58,
  "unlimited_quota": false
}
```
*※ 無制限クォータに設定されている場合、`remain_balance` は `-1`、`unlimited_quota` は `true` を返します。*

### 1.2 所属ユーザーの総アカウント残高照会 (User Balance)
* **パス**: `/v1/user/balance`
* **メソッド**: `GET`
* **ヘッダー**: `Authorization: Bearer sk-your_token`
* **レスポンス例**:
```json
{
  "success": true,
  "remain_balance": 500.00,
  "used_balance": 24.50,
  "unlimited_quota": false
}
```

---

## 2. コンソールアカウント・ウォレット管理（JWT 認証）

### 2.1 ユーザープロフィールの取得
* **エンドポイント**: `/api/v1/user/profile`
* **メソッド**: `GET`
* **レスポンス例**:
```json
{
  "id": "1",
  "username": "user1",
  "email": "user@example.com",
  "mobile": "13800000000",
  "role": "user",
  "user_group": "default",
  "is_active": 1,
  "created_at": "2026-06-01T12:00:00Z"
}
```

### 2.2 ウォレット残高と統計情報の取得
* **エンドポイント**: `/api/v1/user/wallet`
* **メソッド**: `GET`
* **レスポンス例**:
```json
{
  "balance": 500.00,
  "spent": 24.50,
  "affiliate_commission": 15.00,
  "user_level": "VIP 1",
  "discount_rate": 0.95
}
```

### 2.3 チャージ履歴の取得
* **エンドポイント**: `/api/v1/user/recharge_records`
* **メソッド**: `GET`

### 2.4 アフィリエイトコミッションの残高移行
* **エンドポイント**: `/api/v1/user/affiliate/transfer`
* **メソッド**: `POST`
