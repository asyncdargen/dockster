package core

import (
	"context"
	"time"

	"github.com/dargen/dockster/internal/backup"
	"github.com/dargen/dockster/internal/store"
)

// StartBackupScheduler раз в минуту смотрит, не подошло ли время очередной копии.
// Минуты достаточно: мельче cron всё равно не задаётся, а лишние проходы по
// нескольким строкам таблицы ничего не стоят.
func (e *Engine) StartBackupScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e.tickBackups(time.Now())
			}
		}
	}()
}

// tickBackups запускает назначения, у которых расписание уже наступило.
func (e *Engine) tickBackups(now time.Time) {
	list, err := e.db.ListBackupDests()
	if err != nil {
		e.log.Printf("расписание бэкапов: %v", err)
		return
	}
	for _, d := range list {
		if !e.backupDue(d, now) {
			continue
		}
		e.log.Printf("резервная копия по расписанию: %s", d.Name)
		if _, err := e.RunBackup(d.ID, store.BackupKindScheduled); err != nil {
			// «Уже идёт прогон» — обычное дело для длинной копии, шуметь не о чем.
			if !IsBadRequest(err) {
				e.log.Printf("копия %s: %v", d.Name, err)
			}
		}
	}
}

// backupDue отвечает, пора ли снимать копию.
func (e *Engine) backupDue(d *store.BackupDest, now time.Time) bool {
	if !d.Enabled || destBusy(d.ID) {
		return false
	}
	sched, err := backup.ParseSchedule(d.Schedule)
	if err != nil || sched.Empty() {
		return false
	}
	var last time.Time
	if d.LastRunAt != nil {
		last = *d.LastRunAt
	}
	// Расписание без прошлых прогонов даёт первый запуск через интервал: сразу
	// после сохранения настроек бэкап никто не просил.
	next := sched.Next(last, now)
	if next.IsZero() {
		return false
	}
	if sched.Interval > 0 {
		return !next.After(now)
	}
	// Для cron точка отсчёта — прошлый прогон: так догоняется момент, пропущенный
	// выключенной панелью. Прогонов ещё не было — считаем от сохранения настроек,
	// иначе первый запуск не случился бы никогда.
	if last.IsZero() {
		last = d.UpdatedAt
	}
	if last.IsZero() {
		return false
	}
	return !sched.Next(last, last).After(now)
}
