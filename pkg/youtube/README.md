# pkg/youtube

Descarga de vídeos de YouTube con **yt-dlp** como ejecutable externo, integrada
en el motor de descargas de tgdown (cola, pausa, reintento, persistencia en
SQLite, progreso en el panel).

## Por qué yt-dlp y no una librería Go

| | yt-dlp (binario) | github.com/kkdai/youtube/v2 |
|---|---|---|
| Estrellas (dic 2026) | ~212 000 | ~4 000 |
| Último release / commit | 2026.11.23, commits diarios | commit 2026-11-08 |
| Desafío JS de YouTube (n-param, firmas) | resuelto con yt-dlp-ejs + deno/node | lo reimplementa a mano; se rompe con cada cambio del reproductor |
| Calidades > 720p | sí (vídeo+audio separados, une con ffmpeg) | solo da los streams; unir y cortar es cosa nuestra |
| Cortes por tiempo | `--download-sections` | no |

YouTube cambia el reproductor cada pocas semanas. yt-dlp publica el arreglo en
horas y se actualiza solo (botón «Actualizar yt-dlp»), sin recompilar tgdown.

## Contrato

- `Service.Status / Install / Probe / Queue`: los usan `pkg/server/youtube.go`
  (REST `/api/youtube/*`) y `app_youtube.go` (bindings de Wails).
- `Service.Execute`: implementa `downloader.ExternalExecutor`. El motor la llama
  para cada `DownloadItem` con `Source == "youtube"` (ChatID y MessageID a 0).
- Los parámetros de cada tarea (`Task`) se guardan como JSON en
  `storage.external_tasks`, indexados por el ID de la descarga.

## Partes

Dividir es **por tiempo**: cada parte es un `.mp4`/`.webm` reproducible por sí
solo y una descarga independiente en la cola (se pausa, reanuda y reintenta por
separado). El número de partes es `ceil(tamaño / tamaño_de_parte)`, con un
mínimo de 10 s por parte y un máximo de 200. Detalles en `parts.go`.

Limitaciones conocidas:

- Una parte pausada vuelve a empezar desde cero al reanudar (yt-dlp corta con
  ffmpeg y no hay reanudación a mitad). Las partes ya terminadas no se tocan.
  La descarga entera (sin dividir) sí reanuda el `.part` con `--continue`.
- Los cortes caen en fotogramas clave (sin recodificar), así que dos partes
  seguidas pueden solaparse alrededor de un segundo.
- El tamaño de cada parte es una estimación: el bitrate no es constante.

## Ejecutables

Se buscan en `<carpeta de datos>/bin` y después en el `PATH`:

- `yt-dlp`: obligatorio. El botón del panel lo descarga del release oficial
  (`github.com/yt-dlp/yt-dlp/releases/latest`) y verifica el SHA-256 contra
  `SHA2-256SUMS` antes de instalarlo.
- `ffmpeg`: necesario para unir vídeo+audio (> 360p) y para dividir.
  `winget install ffmpeg`.
- `deno`, `node` o `bun`: runtime JS para el desafío de YouTube. Con deno no
  hace falta nada; con node o bun se pasa `--js-runtimes`.

No hay ajuste para escribir la ruta de un ejecutable a mano: los ajustes se
pueden cambiar por la API remota y eso equivaldría a «ejecuta este .exe».

## «Sign in to confirm you're not a bot»

YouTube bloquea las ráfagas de consultas. Tres defensas, de menos a más:

1. **Una consulta por vídeo.** «Ver calidades» guarda el JSON de `yt-dlp -J` en
   `<carpeta de datos>/youtube-cache/<id>.info.json`; cada parte arranca con
   `--load-info-json` y no vuelve a preguntar (antes eran 1 + N consultas, varias
   a la vez). El JSON vale 5 h (las URL caducan a las ~6 h); si una parte recibe
   un 403 con él, se borra y el reintento vuelve a preguntar. Ver `infocache.go`.
2. **Cookies del navegador.** Selector en la vista YouTube (ajuste
   `youtube_cookies_browser`, lista cerrada en `config.YouTubeCookieBrowsers`).
   yt-dlp usa la sesión de YouTube de ese navegador. En Windows Firefox es el
   más fiable: Chrome y Edge cifran sus cookies y bloquean el archivo mientras
   están abiertos (se avisa con `ErrCookies`).
3. **Sin VPN.** Muchas IP de VPN están marcadas.

## Probarlo a mano

1. Abrir tgdown → **YouTube**. Si yt-dlp no aparece, pulsar **Instalar yt-dlp**.
2. Pegar un enlace corto (p. ej. `https://www.youtube.com/watch?v=jNQXAC9IVRw`)
   y pulsar **Ver calidades**. Debe salir la lista con resolución, formato y
   tamaño.
3. Elegir una calidad y **Descargar**. Ir a **Descargas**: la tarea avanza con
   velocidad y ETA, y acaba en `<descargas>/YouTube/<título> [<id>].mp4`.
4. Con un vídeo largo, marcar **Dividir en partes** (p. ej. 100 MB). Cada parte
   sale como una fila propia; pausar una no para las demás, y al terminar quedan
   en `<descargas>/YouTube/<título> [<id>]/… - parte 01 de N.mp4`.

## Tests

`go test ./pkg/youtube` usa el propio binario de test como yt-dlp falso
(`TestMain` + `YT_FAKE=1`): ejecuta procesos reales, lee el progreso por la
tubería, mata el árbol de procesos al pausar y comprueba que reanudar una parte
fallida no vuelve a bajar las que ya terminaron.
