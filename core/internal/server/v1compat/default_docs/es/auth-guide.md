# Primeros pasos y autenticación

Obtén una clave de API en la consola. Con ella puedes consultar los modelos disponibles y enviar tu primera solicitud.

### 1. URL base

```text
{{baseUrl}}
```

Si trabajas en local o en un entorno privado, usa la dirección y el puerto de tu servidor.

### 2. Autenticación

Añade la clave al encabezado HTTP `Authorization` de cada solicitud.

```http
Authorization: Bearer <API_KEY>
```

Para el protocolo nativo de Google también puedes usar el encabezado siguiente.

```http
X-Goog-Api-Key: <API_KEY>
```

Si el cliente no admite encabezados personalizados, los endpoints compatibles aceptan el parámetro de consulta `key`. Es preferible usar un encabezado para evitar que la clave se guarde en los registros de URL.

### 3. Comprueba el acceso

Guarda la clave en la variable de entorno `API_KEY` del servidor y consulta los modelos disponibles.

```bash
curl "{{baseUrl}}/v1/models" \
  -H "Authorization: Bearer $API_KEY"
```

Usa uno de los identificadores `data[].id` como valor de `model` en la solicitud de chat.

> [!IMPORTANT]
> El uso de la clave se factura a tu cuenta. No la incluyas en el código del navegador ni la compartas en capturas de pantalla.
