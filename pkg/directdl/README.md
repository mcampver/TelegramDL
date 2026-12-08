# pkg/directdl

Descarga de archivos por enlace directo `http(s)`, por ejemplo el que genera
una web de descarga de YouTube (`files.workercdn.com/...&fn=..._720p.mp4`),
dentro del motor de tgdown: cola, progreso, pausa, reintento e historial.

## Cómo se usa

Pega el enlace en el cuadro de **Descargas** (el mismo de los enlaces de
Telegram). Los enlaces `t.me` siguen yendo al motor de Telegram; los de vídeo
de YouTube devuelven un aviso para usar la vista YouTube.

## Redes lentas

- **Reanuda por bytes:** escribe en `<nombre>.part` y, tras un corte, pide
  `Range: bytes=N-`. Si el servidor no admite Range, vuelve a empezar.
- **Reconecta solo:** hasta 30 fallos seguidos sin avanzar, con espera
  creciente (2 s → 30 s). Cada intento que avanza pone el contador a cero.
- **Atascos:** 1 minuto sin datos corta la conexión y reconecta.
- Respeta el límite de velocidad de Ajustes.

## Seguridad

- Solo `http`/`https`. El dialer rechaza destinos locales o privados
  (loopback, 10/8, 172.16/12, 192.168/16, link-local, 100.64/10 de Tailscale,
  IPv6 ULA) comprobando la IP ya resuelta en cada conexión: cubre
  redirecciones y DNS rebinding. La API se puede usar en remoto, y sin esto
  serviría para hacer peticiones a la red local del usuario.
- No usa el proxy del entorno (dejaría la comprobación sin efecto).
- El nombre del archivo lo elige un tercero: se sanea con
  `downloader.SanitizeFileName`.
- El enlace lleva tokens: al registro solo va el servidor.

## Enlaces de webs de descarga

Suelen caducar en horas y van atados a la IP que los generó (`_m=` en la URL).
Si se generan con la VPN puesta hay que bajarlos con la VPN puesta. Un 401/403/410
da `ErrForbidden` con ese aviso, sin reintentos en bucle.
