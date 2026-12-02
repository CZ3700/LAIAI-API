# 계정 및 지갑 API

이 섹션에는 **API 키(`sk-xxx`)로 로그인 없이 잔액을 직접 조회하는 인터페이스**와 **콘솔 JWT 토큰으로 계정 및 지갑을 관리하는 인터페이스**가 포함되어 있습니다.

---

## 1. API 키를 통한 잔액 직접 조회 (로그인 불필요)

### 1.1 현재 토큰 할당량 조회 (Token Balance)
* **경로**: `/v1/balance`
* **메서드**: `GET`
* **헤더**: `Authorization: Bearer sk-your_token`
* **응답 예시**:
```json
{
  "success": true,
  "remain_balance": 985.42,
  "used_balance": 14.58,
  "unlimited_quota": false
}
```
*※ 토큰이 무제한 할당량으로 설정된 경우 `remain_balance`는 `-1`, `unlimited_quota`는 `true`를 반환합니다.*

### 1.2 소속 사용자 전체 계정 잔액 조회 (User Balance)
* **경로**: `/v1/user/balance`
* **메서드**: `GET`
* **헤더**: `Authorization: Bearer sk-your_token`
* **응답 예시**:
```json
{
  "success": true,
  "remain_balance": 500.00,
  "used_balance": 24.50,
  "unlimited_quota": false
}
```

---

## 2. 콘솔 계정 및 지갑 관리 (JWT 인증)

### 2.1 사용자 프로필 가져오기
* **엔드포인트**: `/api/v1/user/profile`
* **메서드**: `GET`

### 2.2 지갑 잔액 및 통계 가져오기
* **엔드포인트**: `/api/v1/user/wallet`
* **메서드**: `GET`

### 2.3 충전 기록 가져오기
* **엔드포인트**: `/api/v1/user/recharge_records`
* **메서드**: `GET`

### 2.4 추천인 수수료 전환
* **엔드포인트**: `/api/v1/user/affiliate/transfer`
* **메서드**: `POST`
