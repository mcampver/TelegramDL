package config

// CustomBuild marca esta compilación como propia (no oficial). Mientras no
// esté vacío, el actualizador sigue avisando en el registro de las versiones
// oficiales nuevas pero no las instala: la oficial no trae la integración con
// @JLySearch_bot y la borraría al sustituir el ejecutable (pasó el 2026-12-17).
//
// Vive en su propio archivo para que actualizar desde upstream no lo toque.
// Para volver a recibir actualizaciones oficiales basta con dejarlo vacío.
var CustomBuild = "jly"
