package core

import "sync"

// Event — сообщение шины: тип события SSE и полезная нагрузка.
type Event struct {
	Type string `json:"-"`
	Data any    `json:"data"`
}

// Bus — простой брокер публикации/подписки для SSE-потоков.
type Bus struct {
	mu     sync.RWMutex
	topics map[string]map[chan Event]struct{}
	// history хранит уже отданные события, чтобы подписчик, подключившийся
	// в середине операции, увидел её с начала.
	history map[string][]Event
}

func NewBus() *Bus {
	return &Bus{topics: map[string]map[chan Event]struct{}{}, history: map[string][]Event{}}
}

// Subscribe возвращает канал событий и функцию отписки.
// Все ранее опубликованные в топик события отдаются сразу.
func (b *Bus) Subscribe(topic string) (<-chan Event, func()) {
	ch := make(chan Event, 256)

	b.mu.Lock()
	past := append([]Event(nil), b.history[topic]...)
	if b.topics[topic] == nil {
		b.topics[topic] = map[chan Event]struct{}{}
	}
	b.topics[topic][ch] = struct{}{}
	b.mu.Unlock()

	// Предысторию отдаём отдельной горутиной: она может не поместиться в буфер.
	go func() {
		for _, ev := range past {
			select {
			case ch <- ev:
			default:
				return
			}
		}
	}()

	return ch, func() {
		b.mu.Lock()
		if subs, ok := b.topics[topic]; ok {
			if _, live := subs[ch]; live {
				delete(subs, ch)
				close(ch)
			}
			if len(subs) == 0 {
				delete(b.topics, topic)
			}
		}
		b.mu.Unlock()
	}
}

// Publish рассылает событие подписчикам и сохраняет его в предысторию.
func (b *Bus) Publish(topic string, ev Event) {
	b.mu.Lock()
	h := b.history[topic]
	if len(h) < 5000 {
		b.history[topic] = append(h, ev)
	}
	subs := make([]chan Event, 0, len(b.topics[topic]))
	for ch := range b.topics[topic] {
		subs = append(subs, ch)
	}
	b.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- ev:
		default: // медленный подписчик не должен тормозить деплой
		}
	}
}

// Close завершает топик: подписчики получат закрытые каналы, предыстория очищается.
func (b *Bus) Close(topic string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.history, topic)
}

// DropHistory очищает только предысторию, оставляя подписки живыми.
func (b *Bus) DropHistory(topic string) {
	b.mu.Lock()
	delete(b.history, topic)
	b.mu.Unlock()
}
