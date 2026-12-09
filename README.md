# Golden Gate

Gateway HTTP en Go para centralizar las llamadas de nuestras aplicaciones a APIs externas. Cada llamada pasa por el gateway, se reenvía al servicio de destino y queda registrada (request y response) para poder inspeccionarla desde un dashboard web.

Sirve para dos cosas:

- **Inspeccionar** qué requests hacemos realmente a cada API: headers, body, status y latencia.
- **Punto único de verdad** de las URLs de servicios externos: las apps apuntan al gateway, y cambiar a dónde va cada servicio se hace desde el panel, sin tocar código ni hacer redeploy.

![Dashboard](docs/screenshots/dashboard.png)

## Funcionalidades

### Proxy
- **Rutas por prefijo**: `GET /pagos/charges` se reenvía a `https://pagos.example.com/v1/charges`. Se quita el prefijo y se pega el resto al target, junto con la query.
- **Prefijo más largo gana**: `/api/v1/pagos` tiene prioridad sobre `/api/v1`, y `/pagos` no captura `/pagosx`.
- **Streaming**: los bodies de request y response pasan sin cargarse completos en memoria. Uploads grandes, descargas y SSE funcionan sin agotar la RAM.
- **Un solo pool de conexiones** compartido por todos los servicios.
- **Timeout** configurable para esperar la respuesta del upstream (`UPSTREAM_TIMEOUT`).
- **Errores visibles**: si el upstream no responde, el gateway devuelve 502 y el intento queda registrado igual.
- **Respuestas legibles**: el gateway pide al upstream respuestas sin comprimir, y si llega gzip lo descomprime para el registro.

### Seguridad
- **Token de acceso**: todas las llamadas al proxy deben enviar `X-Golden-Gate-Token`. El gateway lo valida y lo elimina antes de reenviar, así que el upstream nunca lo ve y no se guarda.
- **Dashboard con login** (`/dashboard/login`): se ingresa una vez con usuario y clave, y una cookie de sesión firmada (HttpOnly, SameSite) cubre todo el panel por `SESSION_TTL` (7 días por defecto). El botón "Salir" cierra la sesión. Todas las páginas lo requieren, incluidas las de solo lectura, porque los bodies guardados pueden traer datos sensibles.
- **Cierre por defecto**: si falta `GATEWAY_TOKEN`, el proxy responde 503 en vez de quedar abierto.
- **Protección CSRF**: el panel rechaza formularios enviados desde otros sitios.
- **Redacción de secretos** en lo que se guarda (el upstream siempre recibe los valores reales):
  - Headers: `Authorization`, `Cookie`, `Set-Cookie`, `Proxy-Authorization`, `X-Api-Key`, `X-Auth-Token`, `X-Access-Token`.
  - Query params con nombre de credencial: `key`, `sig`, `pwd`, `pass`, `code`, `auth`, o que contengan `token`, `secret`, `password`, `apikey`, `signature`, `credential` o `session`.

![Inicio de sesión](docs/screenshots/login.png)

![Headers redactados en el registro](docs/screenshots/redaccion.png)

### Registro de requests
- Guarda en SQLite el servicio, método, URL, headers, query, body, status, headers y body de la respuesta, y la duración en ms.
- Corta los bodies sobre `MAX_BODY_BYTES` (1 MiB por defecto) y los marca como truncados.
- Las migraciones vienen dentro del binario y corren solas al arrancar.

### Dashboard
- **Resumen**: una tarjeta por servicio con el total de requests y la hora del último. Los servicios que ya no están configurados pero tienen historial aparecen como "huérfano".
- **Exploración por servicio** (`/dashboard/services/{nombre}`): filtro por rango de fechas (últimas 24 h por defecto), 50 requests por página, headers y bodies formateados, y el comando `curl` equivalente de cada request.

![Exploración de un servicio](docs/screenshots/explorar.png)

### Gestión de rutas desde el panel
- En `/dashboard/config` se agregan, editan, renombran y eliminan rutas con formularios.
- Cada cambio se valida (prefijos duplicados o reservados, nombres repetidos, targets inválidos), se guarda de forma atómica y **queda activo al instante**, sin reiniciar ni redeployar.
- Una sección "Avanzado" permite editar el JSON completo.
- Si alguien edita `service.json` a mano, el gateway también lo recarga en caliente. Si el archivo queda inválido, sigue sirviendo con la última configuración buena.

![Gestor de rutas](docs/screenshots/rutas.png)

### Cuenta de administración
- En `/dashboard/account` se cambia la clave del panel. Se guarda como hash bcrypt en la base, así que sobrevive a los deploys.
- Cambiar la clave cierra todas las demás sesiones abiertas; la tuya sigue activa.
- Mientras se use la clave inicial, el dashboard muestra un aviso para cambiarla.

![Cambio de clave](docs/screenshots/cuenta.png)

## Uso

Las aplicaciones llaman al gateway en vez de a la API directamente:

```sh
# Antes
curl https://pagos.example.com/v1/charges

# Ahora
curl -H "X-Golden-Gate-Token: $GATEWAY_TOKEN" https://<host-del-gateway>/pagos/charges
```

Respuestas del gateway:

| Código | Significado |
|---|---|
| 401 | Falta el header `X-Golden-Gate-Token` o es incorrecto. |
| 404 | Ningún prefijo configurado coincide con la ruta. |
| 502 | El upstream no respondió, o no respondió dentro de `UPSTREAM_TIMEOUT`. |
| 503 | `GATEWAY_TOKEN` no está configurado en el servidor. |

`GET /healthz` responde `ok` sin token (healthcheck de la plataforma).

## Configuración

### Variables de entorno

| Variable | Default | Descripción |
|---|---|---|
| `GATEWAY_TOKEN` | _(vacío)_ | **Obligatoria.** Token que deben enviar los clientes en `X-Golden-Gate-Token`. Sin ella, el proxy responde 503. |
| `EDITOR_USER` | `admin` | Usuario del dashboard. |
| `EDITOR_PASS` | _(vacío)_ | Clave inicial del dashboard. Deja de usarse en cuanto se cambia la clave desde el panel. Si está vacía y no hay clave guardada, se genera una aleatoria y se imprime en el log al arrancar. |
| `SESSION_TTL` | `168h` | Duración de la sesión del panel (duración de Go). |
| `ADMIN_PASSWORD_RESET` | `false` | Recuperación: si es `true`, borra la clave guardada al arrancar y vuelve a `EDITOR_PASS`. Quitarla después de entrar. |
| `CONFIG_PATH` | `./configs/service.json` | Archivo de rutas. En Railway con volumen, por defecto `<volumen>/service.json`. |
| `DB_PATH` | `./data/golden_gate.db` | Base SQLite. En Railway con volumen, por defecto `<volumen>/golden_gate.db`. |
| `DB_DRIVER` | `sqlite` | Driver de base de datos (solo `sqlite`). |
| `PORT` | `8080` | Puerto HTTP. |
| `UPSTREAM_TIMEOUT` | `30s` | Espera máxima por la respuesta del upstream (duración de Go: `10s`, `1m`). No limita el body, así que el streaming sigue funcionando. |
| `MAX_BODY_BYTES` | `1048576` | Bytes máximos que se guardan por body. El resto se reenvía igual, pero no se guarda. |
| `TIME_ZONE` | `America/Santiago` | Zona horaria del dashboard. Las fechas se guardan en UTC. |
| `ENVIRONMENT` | `development` | Reservada para uso futuro. |

### Archivo de rutas (`service.json`)

Normalmente se administra desde el panel, pero el formato es:

```json
{
  "pagos": {
    "base_prefix": "/pagos",
    "target": "https://pagos.example.com/v1"
  }
}
```

Reglas:
- El nombre solo puede tener letras, números, `-` y `_`.
- El prefijo empieza con `/`, no puede ser `/`, empezar con `/dashboard` ni ser `/healthz`, y no puede repetirse.
- El target debe ser una URL `http` o `https` con host.

Si el archivo no existe al arrancar, el gateway lo crea con una configuración de ejemplo.

## Clave del panel

La clave activa se decide en este orden:

1. La clave cambiada desde `/dashboard/account` (guardada en la base).
2. `EDITOR_PASS`.
3. Una clave aleatoria generada al arrancar, que aparece en el log como `dashboard password generated`. Cambia en cada reinicio hasta que se guarde una desde el panel.

**Primer deploy:** define `EDITOR_PASS` (o busca la clave generada en el log), inicia sesión en `/dashboard/login` y cámbiala desde "🔑 Cuenta".

**Si olvidas la clave:** despliega con `ADMIN_PASSWORD_RESET=true`, entra con `EDITOR_PASS`, cambia la clave y quita la variable.

## Despliegue en Railway

El repo está listo para Railway con **Railpack**, el builder por defecto de Railway. `railpack.json` fija el proveedor Go y agrega `ca-certificates` a la imagen. Railpack detecta solo el resto:

| | |
|---|---|
| Go | 1.23.4 (de `go.mod`) |
| Build | `go build -ldflags="-w -s" -o out ./cmd/golden-gate` con `CGO_ENABLED=0` (SQLite es Go puro) |
| Arranque | `./out` |
| Imagen | `railpack-runtime`, corre como root, ~140 MB |

Para revisar el plan localmente: `railpack info .` (CLI: `go install github.com/railwayapp/railpack/cmd/cli@latest`).

### Pasos (una sola vez)

1. **Crear el servicio**: New Project → Deploy from GitHub repo → este repo, en la rama que corresponda (`staging` o `main`). Railway usa Railpack automáticamente.
2. **Agregar un volumen** al servicio con mount path **`/data`** (⌘K → "Volume", o clic derecho en el canvas). La app lo detecta por `RAILWAY_VOLUME_MOUNT_PATH` y guarda ahí la base y las rutas; no hace falta definir `DB_PATH` ni `CONFIG_PATH`. Sin volumen, la app avisa en el log y todo se pierde en cada deploy.
3. **Variables** (Variables → Raw Editor):
   ```
   GATEWAY_TOKEN=<openssl rand -hex 32>
   EDITOR_PASS=<clave inicial>
   ```
   Si omites `EDITOR_PASS`, busca en los logs del deploy la línea `dashboard password generated`.
4. **Healthcheck**: Settings → Deploy → Healthcheck Path = **`/healthz`**. Responde 200 si la base está accesible y no requiere token.
5. **Dominio**: Settings → Networking → Generate Domain. La app escucha en `PORT` (Railway la define; si no, 8080). Si Railway pide el puerto del dominio, usa el que aparece en los logs (`starting server`).
6. Entra a `https://<dominio>/dashboard/login`, **cambia la clave** desde "🔑 Cuenta" y configura las rutas en "⚙ Rutas".

En el primer arranque, si `service.json` no existe en el volumen, se crea con las rutas de ejemplo de `internal/config/default_service.json`. Después se administran solo desde el panel.

### Qué tener en cuenta

- **Una réplica**: Railway no permite réplicas con volumen. Cada redeploy tiene unos segundos de corte, porque el volumen no se puede montar en dos deploys a la vez. La app termina ordenadamente: con SIGTERM deja de aceptar conexiones y espera hasta 20 s a que terminen los requests en curso.
- **Sin `railway.json`**: Railway deprecó "Config as Code". Los servicios nuevos no pueden usarlo y deja de leerse el 2027-01-01. Volumen, variables y healthcheck se configuran en el dashboard (pasos de arriba).
- **HTTPS**: Railway termina TLS y envía `X-Forwarded-Proto: https`, así que la cookie de sesión sale con `Secure`.
- **Tamaño del volumen**: el historial no se borra solo. Vigila el uso en la pestaña del volumen (Hobby: 5 GB).

### Otras plataformas

- **Docker**: `make docker-build && make docker-run` (usa `docker/Dockerfile`). El Dockerfile está en `docker/` y no en la raíz, porque si Railway encuentra un `Dockerfile` en la raíz lo usa en vez de Railpack.
- **Coolify (nixpacks)**: `nixpacks.toml` compila para `linux/arm64`. Las variables se definen en la plataforma, porque el `ENV` del Dockerfile no aplica.

## Desarrollo local

Requisitos: Go 1.23+, [templ](https://templ.guide/) v0.3.924 y Docker (opcional).

```sh
go mod download
go install github.com/a-h/templ/cmd/templ@v0.3.924

GATEWAY_TOKEN=dev EDITOR_PASS=dev-pass make run
```

Dashboard en <http://localhost:8080/dashboard> (usuario `admin`, clave `dev-pass`).

Comandos útiles:

```sh
make generate      # regenera las vistas templ
go test -race ./...
make docker-build && make docker-run
```

## Estructura

```
cmd/golden-gate/         arranque, rutas HTTP, healthcheck y apagado ordenado
config/                  variables de entorno y defaults de Railway
internal/proxy/          dispatcher por prefijo, reverse proxy, captura y redacción
internal/config/         carga, validación, guardado y recarga en caliente de service.json
internal/auth/           clave del panel (bcrypt, generación, reseteo) y sesiones
internal/middleware/     token del gateway y protección CSRF
internal/dashboard/      handlers y vistas templ del panel
internal/storage/        SQLite y queries
migrations/              migraciones goose (embebidas en el binario)
railpack.json            build en Railway
docker/Dockerfile        build con Docker
```
