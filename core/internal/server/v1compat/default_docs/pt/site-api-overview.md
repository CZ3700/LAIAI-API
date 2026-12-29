# API da plataforma e autenticação

A API da plataforma permite gerenciar chaves de API, consultar o uso e a cobrança e acessar as configurações da conta. A URL base é `{{baseUrl}}/api/v1`.

### 1. Entre na conta para obter um JWT

`POST /api/v1/auth/login`

```json
{
  "username": "your_username",
  "password": "your_password",
  "login_type": "username"
}
```

O campo opcional `login_type` aceita `username`, `email` e `mobile`. Se for omitido, o padrão é `username`.

### 2. Autentique as solicitações de gerenciamento

Use o valor de `token` da resposta no cabeçalho `Authorization` das solicitações protegidas. As rotas públicas e de cadastro dispensam esse token.

```http
Authorization: Bearer <JWT>
```

> [!IMPORTANT]
> O JWT é temporário. Mantenha-o em sigilo. Para chamar um modelo, use uma chave de API criada no console.
