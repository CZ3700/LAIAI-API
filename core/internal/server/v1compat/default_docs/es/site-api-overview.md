# API de la plataforma y autenticación

La API de la plataforma permite gestionar claves de API, consultar el consumo y la facturación y acceder a la configuración de la cuenta. La URL base es `{{baseUrl}}/api/v1`.

### 1. Inicia sesión para obtener un JWT

`POST /api/v1/auth/login`

```json
{
  "username": "your_username",
  "password": "your_password",
  "login_type": "username"
}
```

El campo opcional `login_type` admite `username`, `email` y `mobile`. Si lo omites, se usa `username`.

### 2. Autentica las solicitudes de gestión

Usa el valor de `token` de la respuesta en el encabezado `Authorization` de las solicitudes protegidas. Las rutas públicas y de registro no requieren este token.

```http
Authorization: Bearer <JWT>
```

> [!IMPORTANT]
> El JWT es temporal. Mantenlo en privado. Para llamar a un modelo utiliza una clave de API creada en la consola.
