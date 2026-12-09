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
- Guarda en la base de datos el servicio, método, URL, headers, query, body, status, headers y body de la respuesta, y la duración en ms.
- **Base de datos**: PostgreSQL si está definida `DATABASE_URL` (producción), o SQLite en un archivo local (desarrollo). Todo vive en la base: historial, rutas, clave del panel y sesiones.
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
- Las rutas se guardan en la base de datos, así que sobreviven a los redeploys. Con varias réplicas, cada una toma los cambios de las demás en menos de 10 s.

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
| `DATABASE_URL` | _(vacío)_ | **Producción.** URL de PostgreSQL (en Railway: `${{Postgres.DATABASE_URL}}`). Si está vacía se usa SQLite en `DB_PATH`. |
| `DB_SCHEMA` | `golden_gate` | Schema de Postgres donde van **todas** las tablas del gateway; se crea solo si no existe. Así una base compartida con otras apps no se mezcla (ni su tabla de migraciones). `public` para usar el schema por defecto. |
| `DB_PATH` | `./data/golden_gate.db` | Archivo SQLite, solo sin `DATABASE_URL`. En Railway con volumen, por defecto `<volumen>/golden_gate.db`. |
| `CONFIG_PATH` | `./configs/service.json` | Rutas iniciales: se cargan **solo la primera vez**, cuando la base no tiene rutas. Si el archivo no existe, se usan las de ejemplo del binario. |
| `PORT` | `8080` | Puerto HTTP. |
| `UPSTREAM_TIMEOUT` | `30s` | Espera máxima por la respuesta del upstream (duración de Go: `10s`, `1m`). No limita el body, así que el streaming sigue funcionando. |
| `MAX_BODY_BYTES` | `1048576` | Bytes máximos que se guardan por body. El resto se reenvía igual, pero no se guarda. |
| `TIME_ZONE` | `America/Santiago` | Zona horaria del dashboard. Las fechas se guardan en UTC. |
| `ENVIRONMENT` | `development` | Reservada para uso futuro. |

### Rutas

Las rutas viven en la base de datos y se administran desde el panel ("⚙ Rutas", o "Avanzado" para editar el JSON completo). El archivo `CONFIG_PATH` solo se lee la primera vez, para cargar las rutas iniciales. El formato es:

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
2. **Agregar Postgres**: en el proyecto, + New → Database → PostgreSQL. Ahí se guardan rutas, clave, sesiones e historial, y sobreviven a cualquier redeploy del gateway.
3. **Variables** (Variables → Raw Editor):
   ```
   DATABASE_URL=${{Postgres.DATABASE_URL}}
   GATEWAY_TOKEN=<openssl rand -hex 32>
   EDITOR_PASS=<clave inicial>
   ```
   `${{Postgres.DATABASE_URL}}` es una referencia: Railway la reemplaza por la URL interna de la base. Si el servicio de base no se llama `Postgres`, usa su nombre.

   **Se puede usar una base que ya tiene datos de otra app.** El gateway crea su propio schema (`golden_gate`, configurable con `DB_SCHEMA`) y no toca nada fuera de él: ni tablas, ni datos, ni la tabla `goose_db_version` de otra app. El usuario de la base necesita permiso para `CREATE SCHEMA` (el de Railway lo tiene).
   Si omites `EDITOR_PASS`, busca en los logs del deploy la línea `dashboard password generated`.
4. **Healthcheck**: Settings → Deploy → Healthcheck Path = **`/healthz`**. Responde 200 si la base está accesible y no requiere token.
5. **Dominio**: Settings → Networking → Generate Domain. La app escucha en `PORT` (Railway la define; si no, 8080). Si Railway pide el puerto del dominio, usa el que aparece en los logs (`starting server`).
6. Entra a `https://<dominio>/dashboard/login`, **cambia la clave** desde "🔑 Cuenta" y configura las rutas en "⚙ Rutas".

En el primer arranque, con la base vacía, las rutas se cargan desde `CONFIG_PATH` o, si no existe, desde las de ejemplo de `internal/config/default_service.json`. Después se administran solo desde el panel.

**Sin `DATABASE_URL` y sin volumen, todo se borra en cada deploy.** En ese caso el panel muestra un aviso rojo y el log un warning. Como alternativa a Postgres, sirve un volumen montado en `/data`: la app lo detecta y guarda ahí su archivo SQLite, pero queda limitada a una réplica.

### Qué tener en cuenta

- **Redeploys**: la app termina ordenadamente: con SIGTERM deja de aceptar conexiones y espera hasta 20 s a que terminen los requests en curso. Con Postgres no hay volumen que montar, así que los deploys no cortan el servicio y se pueden usar réplicas.
- **Sin `railway.json`**: Railway deprecó "Config as Code". Los servicios nuevos no pueden usarlo y deja de leerse el 2027-01-01. Base, variables y healthcheck se configuran en el dashboard (pasos de arriba).
- **HTTPS**: Railway termina TLS y envía `X-Forwarded-Proto: https`, así que la cookie de sesión sale con `Secure`.
- **Tamaño de la base**: el historial no se borra solo. Vigila el uso del servicio Postgres en Railway.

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
go test -race ./...  # SQLite; los tests de Postgres se saltan

# Tests también contra Postgres (cada test usa un schema aislado):
docker run -d --name gg-pg -e POSTGRES_PASSWORD=pg -p 55432:5432 postgres:16-alpine
TEST_DATABASE_URL=postgres://postgres:pg@localhost:55432/postgres go test ./...
make docker-build && make docker-run
```

## Estructura

```
cmd/golden-gate/         arranque, rutas HTTP, healthcheck y apagado ordenado
config/                  variables de entorno y defaults de Railway
internal/proxy/          dispatcher por prefijo, reverse proxy, captura y redacción
internal/config/         rutas: validación, guardado en la base y sincronización entre réplicas
internal/auth/           clave del panel (bcrypt, generación, reseteo) y sesiones
internal/middleware/     token del gateway y protección CSRF
internal/dashboard/      handlers y vistas templ del panel
internal/storage/        conexión (PostgreSQL o SQLite), queries y helpers de test
migrations/              migraciones goose (embebidas en el binario)
railpack.json            build en Railway
docker/Dockerfile        build con Docker
```
