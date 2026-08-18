package backup

import (
	"testing"
	"time"
)

func TestParseScheduleInterval(t *testing.T) {
	cases := map[string]time.Duration{
		"6h":     6 * time.Hour,
		"30m":    30 * time.Minute,
		"1d":     24 * time.Hour,
		"  12h ": 12 * time.Hour,
		"7d":     7 * 24 * time.Hour,
	}
	for spec, want := range cases {
		s, err := ParseSchedule(spec)
		if err != nil {
			t.Fatalf("%q: %v", spec, err)
		}
		if s.Interval != want {
			t.Errorf("%q: интервал %v, ожидался %v", spec, s.Interval, want)
		}
	}
}

func TestParseScheduleErrors(t *testing.T) {
	for _, spec := range []string{"каждый день", "10s", "0 3 * *", "* * * * 9", "61 * * * *", "0 3 * * */0"} {
		if _, err := ParseSchedule(spec); err == nil {
			t.Errorf("%q принято, хотя разбираться не должно", spec)
		}
	}
}

func TestEmptyScheduleNeverRuns(t *testing.T) {
	s, err := ParseSchedule("  ")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Empty() {
		t.Fatal("пустая строка должна давать пустое расписание")
	}
	if next := s.Next(time.Time{}, time.Now()); !next.IsZero() {
		t.Errorf("пустое расписание вернуло время прогона: %v", next)
	}
}

func TestIntervalNext(t *testing.T) {
	s, err := ParseSchedule("6h")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

	// Прогонов не было: первый — через интервал, а не немедленно.
	if got := s.Next(time.Time{}, now); !got.Equal(now.Add(6 * time.Hour)) {
		t.Errorf("первый прогон %v, ожидался %v", got, now.Add(6*time.Hour))
	}
	// Обычный случай: прошлый прогон плюс интервал.
	last := now.Add(-2 * time.Hour)
	if got := s.Next(last, now); !got.Equal(last.Add(6 * time.Hour)) {
		t.Errorf("следующий прогон %v, ожидался %v", got, last.Add(6*time.Hour))
	}
	// Панель простояла дольше интервала — копию снимаем сразу.
	if got := s.Next(now.Add(-9*time.Hour), now); !got.Equal(now) {
		t.Errorf("просроченный прогон %v, ожидался %v", got, now)
	}
}

func TestCronNext(t *testing.T) {
	cases := []struct {
		spec string
		from time.Time
		want time.Time
	}{
		{
			// Каждую ночь в 03:00.
			spec: "0 3 * * *",
			from: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
			want: time.Date(2026, 3, 2, 3, 0, 0, 0, time.UTC),
		},
		{
			// Каждые 15 минут.
			spec: "*/15 * * * *",
			from: time.Date(2026, 3, 1, 12, 3, 0, 0, time.UTC),
			want: time.Date(2026, 3, 1, 12, 15, 0, 0, time.UTC),
		},
		{
			// По понедельникам в 04:30; 2 марта 2026 — понедельник.
			spec: "30 4 * * 1",
			from: time.Date(2026, 2, 27, 5, 0, 0, 0, time.UTC),
			want: time.Date(2026, 3, 2, 4, 30, 0, 0, time.UTC),
		},
		{
			// Первое число каждого месяца в полночь.
			spec: "0 0 1 * *",
			from: time.Date(2026, 3, 15, 8, 0, 0, 0, time.UTC),
			want: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			// Воскресенье может быть и седьмым днём недели.
			spec: "0 2 * * 7",
			from: time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC),
			want: time.Date(2026, 3, 8, 2, 0, 0, 0, time.UTC),
		},
	}
	for _, c := range cases {
		s, err := ParseSchedule(c.spec)
		if err != nil {
			t.Fatalf("%q: %v", c.spec, err)
		}
		got := s.Next(time.Time{}, c.from)
		if !got.Equal(c.want) {
			t.Errorf("%q от %v: получено %v, ожидалось %v", c.spec, c.from, got, c.want)
		}
	}
}

func TestDescribe(t *testing.T) {
	cases := map[string]string{
		"":          "только вручную",
		"6h":        "каждые 6 ч",
		"1d":        "каждые 1 сут",
		"90m":       "каждые 90 мин",
		"0 3 * * *": "по cron 0 3 * * *",
		"чепуха":    "расписание с ошибкой",
	}
	for spec, want := range cases {
		if got := Describe(spec); got != want {
			t.Errorf("Describe(%q) = %q, ожидалось %q", spec, got, want)
		}
	}
}
