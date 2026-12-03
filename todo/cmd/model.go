package main

import "math/rand/v2"

type Todo struct {
	ID   int
	Text string
	Done bool
}

type Todos struct {
	list   []Todo
	nextID int
}

func (t *Todos) List() []Todo {
	return t.list
}

func (t *Todos) Add() {
	t.list = append(t.list, Todo{
		ID:   t.nextID,
		Text: "",
		Done: false,
	})
	t.nextID++
}

func (t *Todos) Toggle(id int) {
	for i := range t.list {
		if t.list[i].ID != id {
			continue
		}

		t.list[i].Done = !t.list[i].Done
		break
	}
}

func (t *Todos) EditText(id int, text string) {
	for i := range t.list {
		if t.list[i].ID != id {
			continue
		}

		t.list[i].Text = text
		break
	}
}

func (t *Todos) Delete(id int) {
	newList := make([]Todo, 0)

	for _, todo := range t.list {
		if todo.ID == id {
			continue
		}

		newList = append(newList, todo)
	}

	t.list = newList
}

func (t *Todos) Suffle() {
	rand.Shuffle(len(t.list), func(i, j int) {
		t.list[i], t.list[j] = t.list[j], t.list[i]
	})
}
