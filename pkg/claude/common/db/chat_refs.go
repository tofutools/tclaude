package db

import "encoding/json"

// What the chat needs of tasks and agents that a text names by their ids.

// FindGroupTasks returns the tasks with these ids, those that are there.
func FindGroupTasks(ids []string) ([]*GroupTask, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanGroupTask, `SELECT `+groupTaskCols+` FROM group_tasks WHERE id IN (SELECT value FROM json_each(?))`, string(list))
}

// GroupTaskChangesSince returns the tasks that changed after that entry of the boards'
// history, and the last entry. With after < 0 it returns the last entry alone.
func GroupTaskChangesSince(after int64) (ids []string, last int64, err error) {
	d, err := Open()
	if err != nil {
		return nil, after, err
	}
	if err := d.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM group_task_events`).Scan(&last); err != nil || after < 0 || last <= after {
		return nil, last, err
	}
	ids, err = queryRows(d, func(s rowScanner) (id string, err error) { return id, s.Scan(&id) },
		`SELECT DISTINCT task_id FROM group_task_events WHERE id > ? AND id <= ? ORDER BY 1`, after, last)
	return ids, last, err
}

// FindChatPosts returns the posts with these ids, those that are there, deleted ones too.
func FindChatPosts(ids []string) ([]*ChatPost, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	return queryRows(d, scanChatPost, chatPostSelect+` WHERE p.id IN (SELECT value FROM json_each(?))`, string(list))
}

// GroupTaskTitle is what a task is found by.
type GroupTaskTitle struct{ ID, Title string }

// GroupTaskTitles lists the tasks on the groups' boards that are not archived, the one that
// changed last first.
func GroupTaskTitles(groups []int64) ([]GroupTaskTitle, error) {
	d, err := Open()
	if err != nil {
		return nil, err
	}
	if groups == nil {
		groups = []int64{}
	}
	list, err := json.Marshal(groups)
	if err != nil {
		return nil, err
	}
	return queryRows(d, func(s rowScanner) (t GroupTaskTitle, err error) { return t, s.Scan(&t.ID, &t.Title) },
		`SELECT id, title FROM group_tasks WHERE group_id IN (SELECT value FROM json_each(?)) AND archived_at IS NULL ORDER BY updated_at DESC, id`, string(list))
}
