package backup

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Расписание задаётся одной строкой — как auto_update_cron в настройках.
// Понимаем два вида: интервал («6h», «30m», «1d») и cron из пяти полей
// («0 3 * * *»). Интервал проще для человека, cron — для «каждую ночь в три».

// Schedule — разобранное расписание.
type Schedule struct {
	// Interval > 0 — расписание задано интервалом.
	Interval time.Duration
	// cron-поля; nil, когда расписание задано интервалом.
	minutes  []int
	hours    []int
	days     []int
	months   []int
	weekdays []int
	raw      string
}

// Empty сообщает, что расписания нет: прогоны только вручную.
func (s Schedule) Empty() bool { return s.Interval == 0 && s.minutes == nil }

func (s Schedule) String() string { return s.raw }

// ParseSchedule разбирает строку расписания. Пустая строка — «по расписанию не запускать».
func ParseSchedule(spec string) (Schedule, error) {
	raw := strings.TrimSpace(spec)
	if raw == "" {
		return Schedule{}, nil
	}
	if fields := strings.Fields(raw); len(fields) == 5 {
		return parseCron(raw, fields)
	}
	d, err := ParseInterval(raw)
	if err != nil {
		return Schedule{}, err
	}
	return Schedule{Interval: d, raw: raw}, nil
}

// ParseInterval понимает продолжительности Go плюс суффикс d — сутки.
func ParseInterval(spec string) (time.Duration, error) {
	v := strings.ToLower(strings.TrimSpace(spec))
	if v == "" {
		return 0, fmt.Errorf("пустой интервал")
	}
	if strings.HasSuffix(v, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(v, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("не понимаю интервал «%s»", spec)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("не понимаю расписание «%s»: ожидается интервал (6h, 30m, 1d) или cron из пяти полей", spec)
	}
	if d < time.Minute {
		return 0, fmt.Errorf("интервал меньше минуты не имеет смысла")
	}
	return d, nil
}

func parseCron(raw string, fields []string) (Schedule, error) {
	s := Schedule{raw: raw}
	var err error
	if s.minutes, err = cronField(fields[0], 0, 59); err != nil {
		return Schedule{}, fmt.Errorf("минуты: %w", err)
	}
	if s.hours, err = cronField(fields[1], 0, 23); err != nil {
		return Schedule{}, fmt.Errorf("часы: %w", err)
	}
	if s.days, err = cronField(fields[2], 1, 31); err != nil {
		return Schedule{}, fmt.Errorf("дни месяца: %w", err)
	}
	if s.months, err = cronField(fields[3], 1, 12); err != nil {
		return Schedule{}, fmt.Errorf("месяцы: %w", err)
	}
	if s.weekdays, err = cronField(fields[4], 0, 7); err != nil {
		return Schedule{}, fmt.Errorf("дни недели: %w", err)
	}
	// 7 — то же воскресенье, что и 0: так пишут и в crontab.
	for i, d := range s.weekdays {
		if d == 7 {
			s.weekdays[i] = 0
		}
	}
	return s, nil
}

// cronField разбирает одно поле: *, */n, списки и диапазоны.
func cronField(spec string, min, max int) ([]int, error) {
	out := map[int]bool{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("пустой элемент списка")
		}
		step := 1
		if i := strings.Index(part, "/"); i >= 0 {
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("некорректный шаг в «%s»", part)
			}
			step = n
			part = part[:i]
		}
		from, to := min, max
		switch {
		case part == "*" || part == "":
			// диапазон целиком
		case strings.Contains(part, "-"):
			bounds := strings.SplitN(part, "-", 2)
			a, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			b, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 != nil || err2 != nil {
				return nil, fmt.Errorf("некорректный диапазон «%s»", part)
			}
			from, to = a, b
		default:
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil, fmt.Errorf("не число: «%s»", part)
			}
			from, to = n, n
		}
		if from < min || to > max || from > to {
			return nil, fmt.Errorf("значение вне диапазона %d–%d", min, max)
		}
		for v := from; v <= to; v += step {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("поле пусто")
	}
	list := make([]int, 0, len(out))
	for v := range out {
		list = append(list, v)
	}
	// Порядок не важен для проверки совпадения, но со стабильным списком
	// сравнивать результаты в тестах куда приятнее.
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j] < list[j-1]; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
	return list, nil
}

// Next возвращает момент следующего прогона. last — время предыдущего прогона
// (нулевое, если прогонов ещё не было). Нулевое время в ответе означает «никогда».
func (s Schedule) Next(last, now time.Time) time.Time {
	switch {
	case s.Empty():
		return time.Time{}
	case s.Interval > 0:
		if last.IsZero() {
			// Первый прогон не устраиваем сразу после сохранения настроек:
			// иначе включение расписания превращается в незапрошенный бэкап.
			return now.Add(s.Interval)
		}
		next := last.Add(s.Interval)
		if next.Before(now) {
			return now
		}
		return next
	default:
		return s.nextCron(now)
	}
}

// nextCron ищет ближайшую подходящую минуту в пределах четырёх лет вперёд.
func (s Schedule) nextCron(now time.Time) time.Time {
	t := now.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(4, 0, 0)
	for t.Before(limit) {
		if !contains(s.months, int(t.Month())) {
			t = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location()).AddDate(0, 1, 0)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).AddDate(0, 0, 1)
			continue
		}
		if !contains(s.hours, t.Hour()) {
			t = t.Truncate(time.Hour).Add(time.Hour)
			continue
		}
		if !contains(s.minutes, t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// dayMatches повторяет правило cron: если и день месяца, и день недели заданы
// не «звёздочкой», подходит совпадение любого из них.
func (s Schedule) dayMatches(t time.Time) bool {
	domAny := len(s.days) == 31
	dowAny := len(s.weekdays) == 7 || len(s.weekdays) == 8
	dom := contains(s.days, t.Day())
	dow := contains(s.weekdays, int(t.Weekday()))
	switch {
	case domAny && dowAny:
		return true
	case domAny:
		return dow
	case dowAny:
		return dom
	default:
		return dom || dow
	}
}

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Describe переводит расписание на человеческий язык для интерфейса.
func Describe(spec string) string {
	s, err := ParseSchedule(spec)
	if err != nil {
		return "расписание с ошибкой"
	}
	switch {
	case s.Empty():
		return "только вручную"
	case s.Interval > 0:
		return "каждые " + humanDuration(s.Interval)
	default:
		return "по cron " + s.raw
	}
}

func humanDuration(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%d сут", int(d/(24*time.Hour)))
	case d%time.Hour == 0:
		return fmt.Sprintf("%d ч", int(d/time.Hour))
	default:
		return fmt.Sprintf("%d мин", int(d/time.Minute))
	}
}
