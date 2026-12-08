package storage

// Tareas externas: descargas que no salen de Telegram (hoy, YouTube). La fila
// de downloads guarda lo común (estado, progreso, ruta) y esta tabla guarda lo
// que solo entiende el servicio que la ejecuta, como JSON opaco. Así el motor
// de descargas no necesita columnas nuevas por cada origen.
//
// No hay clave foránea hacia downloads a propósito: el servicio guarda la
// tarea ANTES de encolar la descarga (el job puede arrancar en cuanto se
// encola y tiene que encontrar sus parámetros), y en ese instante la fila de
// downloads todavía no existe. Las huérfanas se limpian al borrar la descarga
// y, por si acaso, al limpiar el historial (solo las de más de una hora, para
// no pisar una tarea recién creada cuya descarga aún no se ha guardado).

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrExternalTaskNotFound indica que no hay tarea guardada para ese ID.
var ErrExternalTaskNotFound = errors.New("external task not found")

// orphanExternalTaskAge es la antigüedad mínima de una tarea sin descarga
// asociada para considerarla huérfana.
const orphanExternalTaskAge = time.Hour

// SaveExternalTask guarda (o reemplaza) el JSON de una tarea externa.
func (s *Storage) SaveExternalTask(downloadID, source, payload string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO external_tasks (download_id, source, payload, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(download_id) DO UPDATE SET source=excluded.source, payload=excluded.payload`,
		downloadID, source, payload, time.Now().Unix())
	return err
}

// LoadExternalTask devuelve el JSON de la tarea externa de esa descarga.
func (s *Storage) LoadExternalTask(downloadID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var payload string
	err := s.db.QueryRow("SELECT payload FROM external_tasks WHERE download_id=?", downloadID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrExternalTaskNotFound
	}
	return payload, err
}

// DeleteExternalTask borra la tarea externa de esa descarga, si existe.
func (s *Storage) DeleteExternalTask(downloadID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec("DELETE FROM external_tasks WHERE download_id=?", downloadID)
	return err
}

// deleteOrphanExternalTasksLocked borra las tareas sin descarga asociada que
// tengan más de orphanExternalTaskAge. Requiere s.mu tomado.
func (s *Storage) deleteOrphanExternalTasksLocked() error {
	limit := time.Now().Add(-orphanExternalTaskAge).Unix()
	if _, err := s.db.Exec(`DELETE FROM external_tasks
		WHERE created_at < ? AND download_id NOT IN (SELECT id FROM downloads)`, limit); err != nil {
		return fmt.Errorf("error al borrar tareas externas huérfanas: %w", err)
	}
	return nil
}
