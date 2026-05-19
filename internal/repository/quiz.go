package repository

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/google/uuid"
	"github.com/lib/pq"

	"github.com/quizgen/quizgen/internal/models"
)

// QuizRepository handles all quiz-related DB operations.
type QuizRepository struct {
	db *sql.DB
}

func NewQuizRepository(db *sql.DB) *QuizRepository {
	return &QuizRepository{db: db}
}

// ── Quiz CRUD ─────────────────────────────────────────────────────────────────

func (r *QuizRepository) Create(ctx context.Context, q *models.Quiz) error {
	query := `
		INSERT INTO quizzes
			(id, user_id, title, subject, grade, topic, description,
			 source_text, source_filename,
			 time_limit_secs, attempt_limit, shuffle_questions, shuffle_answers, status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING created_at, updated_at`

	if q.ID == uuid.Nil {
		q.ID = uuid.New()
	}

	return r.db.QueryRowContext(ctx, query,
		q.ID, q.UserID, q.Title, q.Subject, q.Grade, q.Topic, q.Description,
		q.SourceText, q.SourceFilename,
		q.TimeLimitSecs, q.AttemptLimit, q.ShuffleQuestions, q.ShuffleAnswers, q.Status,
	).Scan(&q.CreatedAt, &q.UpdatedAt)
}

func (r *QuizRepository) GetByID(ctx context.Context, id uuid.UUID) (*models.Quiz, error) {
	q := &models.Quiz{}
	err := r.db.QueryRowContext(ctx, `
		SELECT id, user_id, title, subject, grade, topic, description,
		       source_filename, time_limit_secs, attempt_limit,
		       shuffle_questions, shuffle_answers, status, created_at, updated_at
		FROM quizzes WHERE id = $1`, id,
	).Scan(
		&q.ID, &q.UserID, &q.Title, &q.Subject, &q.Grade, &q.Topic, &q.Description,
		&q.SourceFilename, &q.TimeLimitSecs, &q.AttemptLimit,
		&q.ShuffleQuestions, &q.ShuffleAnswers, &q.Status, &q.CreatedAt, &q.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return q, err
}

func (r *QuizRepository) ListByUser(ctx context.Context, userID uuid.UUID) ([]models.Quiz, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, user_id, title, subject, grade, topic, description,
		       source_filename, time_limit_secs, attempt_limit,
		       shuffle_questions, shuffle_answers, status, created_at, updated_at
		FROM quizzes WHERE user_id = $1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var quizzes []models.Quiz
	for rows.Next() {
		var q models.Quiz
		if err := rows.Scan(
			&q.ID, &q.UserID, &q.Title, &q.Subject, &q.Grade, &q.Topic, &q.Description,
			&q.SourceFilename, &q.TimeLimitSecs, &q.AttemptLimit,
			&q.ShuffleQuestions, &q.ShuffleAnswers, &q.Status, &q.CreatedAt, &q.UpdatedAt,
		); err != nil {
			return nil, err
		}
		quizzes = append(quizzes, q)
	}
	return quizzes, rows.Err()
}

func (r *QuizRepository) Update(ctx context.Context, q *models.Quiz) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE quizzes SET
			title=$1, subject=$2, grade=$3, topic=$4, description=$5,
			time_limit_secs=$6, attempt_limit=$7,
			shuffle_questions=$8, shuffle_answers=$9, status=$10
		WHERE id=$11 AND user_id=$12`,
		q.Title, q.Subject, q.Grade, q.Topic, q.Description,
		q.TimeLimitSecs, q.AttemptLimit,
		q.ShuffleQuestions, q.ShuffleAnswers, q.Status,
		q.ID, q.UserID,
	)
	return err
}

func (r *QuizRepository) Delete(ctx context.Context, id, userID uuid.UUID) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM quizzes WHERE id=$1 AND user_id=$2`, id, userID)
	return err
}

// ── Questions ─────────────────────────────────────────────────────────────────

func (r *QuizRepository) SaveQuestions(ctx context.Context, quizID uuid.UUID, questions []models.Question) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Remove existing
	if _, err := tx.ExecContext(ctx, `DELETE FROM questions WHERE quiz_id=$1`, quizID); err != nil {
		return err
	}

	for i := range questions {
		q := &questions[i]
		if q.ID == uuid.Nil {
			q.ID = uuid.New()
		}
		q.Position = i

		err := tx.QueryRowContext(ctx, `
			INSERT INTO questions (id, quiz_id, position, type, text, explanation, time_limit_secs)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			RETURNING created_at, updated_at`,
			q.ID, quizID, q.Position, q.Type, q.Text, q.Explanation, q.TimeLimitSecs,
		).Scan(&q.CreatedAt, &q.UpdatedAt)
		if err != nil {
			return fmt.Errorf("insert question %d: %w", i, err)
		}

		for j := range q.Answers {
			a := &q.Answers[j]
			if a.ID == uuid.Nil {
				a.ID = uuid.New()
			}
			a.Position = j

			err := tx.QueryRowContext(ctx, `
				INSERT INTO answers (id, question_id, position, text, is_correct)
				VALUES ($1,$2,$3,$4,$5)
				RETURNING created_at`,
				a.ID, q.ID, a.Position, a.Text, a.IsCorrect,
			).Scan(&a.CreatedAt)
			if err != nil {
				return fmt.Errorf("insert answer %d.%d: %w", i, j, err)
			}
		}
	}

	return tx.Commit()
}

func (r *QuizRepository) GetQuestions(ctx context.Context, quizID uuid.UUID) ([]models.Question, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, quiz_id, position, type, text, explanation, time_limit_secs, created_at, updated_at
		FROM questions WHERE quiz_id=$1 ORDER BY position`, quizID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var questions []models.Question
	for rows.Next() {
		var q models.Question
		if err := rows.Scan(
			&q.ID, &q.QuizID, &q.Position, &q.Type, &q.Text,
			&q.Explanation, &q.TimeLimitSecs, &q.CreatedAt, &q.UpdatedAt,
		); err != nil {
			return nil, err
		}
		questions = append(questions, q)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Load answers
	for i := range questions {
		aRows, err := r.db.QueryContext(ctx, `
			SELECT id, question_id, position, text, is_correct, created_at
			FROM answers WHERE question_id=$1 ORDER BY position`, questions[i].ID)
		if err != nil {
			return nil, err
		}
		for aRows.Next() {
			var a models.Answer
			if err := aRows.Scan(&a.ID, &a.QuestionID, &a.Position, &a.Text, &a.IsCorrect, &a.CreatedAt); err != nil {
				aRows.Close()
				return nil, err
			}
			questions[i].Answers = append(questions[i].Answers, a)
		}
		aRows.Close()
	}

	return questions, nil
}

// ── Sessions ──────────────────────────────────────────────────────────────────

func (r *QuizRepository) CreateSession(ctx context.Context, s *models.QuizSession) error {
	if s.ID == uuid.Nil {
		s.ID = uuid.New()
	}
	return r.db.QueryRowContext(ctx, `
		INSERT INTO quiz_sessions (id, quiz_id, token, student_name, attempt_num)
		VALUES ($1,$2,$3,$4,$5)
		RETURNING created_at`,
		s.ID, s.QuizID, s.Token, s.StudentName, s.AttemptNum,
	).Scan(&s.CreatedAt)
}

func (r *QuizRepository) GetSessionByToken(ctx context.Context, token string) (*models.QuizSession, error) {
	s := &models.QuizSession{}
	err := r.db.QueryRowContext(ctx, `
		SELECT id, quiz_id, token, student_name, started_at, finished_at, score, attempt_num, created_at
		FROM quiz_sessions WHERE token=$1`, token,
	).Scan(&s.ID, &s.QuizID, &s.Token, &s.StudentName,
		&s.StartedAt, &s.FinishedAt, &s.Score, &s.AttemptNum, &s.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return s, err
}

func (r *QuizRepository) FinishSession(ctx context.Context, sessionID uuid.UUID, score float64) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE quiz_sessions SET finished_at=NOW(), score=$1 WHERE id=$2`,
		score, sessionID)
	return err
}

func (r *QuizRepository) StartSession(ctx context.Context, sessionID uuid.UUID) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE quiz_sessions SET started_at=NOW() WHERE id=$1 AND started_at IS NULL`,
		sessionID)
	return err
}

func (r *QuizRepository) SaveSessionAnswer(ctx context.Context, a *models.SessionAnswer) error {
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO session_answers (id, session_id, question_id, selected_answer_ids, is_correct)
		VALUES ($1,$2,$3,$4,$5)`,
		a.ID, a.SessionID, a.QuestionID,
		pq.Array(a.SelectedAnswerIDs), a.IsCorrect,
	)
	return err
}

func (r *QuizRepository) GetStats(ctx context.Context, quizID, userID uuid.UUID) (*models.QuizStats, error) {
	quiz, err := r.GetByID(ctx, quizID)
	if err != nil || quiz == nil || quiz.UserID != userID {
		return nil, fmt.Errorf("quiz not found or access denied")
	}

	stats := &models.QuizStats{QuizID: quizID, Title: quiz.Title}

	row := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(finished_at), COALESCE(AVG(score),0)
		FROM quiz_sessions WHERE quiz_id=$1`, quizID)
	if err := row.Scan(&stats.TotalSessions, &stats.Completed, &stats.AvgScore); err != nil {
		return nil, err
	}

	qRows, err := r.db.QueryContext(ctx, `
		SELECT q.id, q.text,
		       SUM(CASE WHEN sa.is_correct THEN 1 ELSE 0 END),
		       COUNT(sa.id)
		FROM questions q
		LEFT JOIN session_answers sa ON sa.question_id = q.id
		WHERE q.quiz_id=$1
		GROUP BY q.id, q.text, q.position
		ORDER BY q.position`, quizID)
	if err != nil {
		return nil, err
	}
	defer qRows.Close()

	for qRows.Next() {
		var qs models.QuestionStat
		if err := qRows.Scan(&qs.QuestionID, &qs.Text, &qs.CorrectCount, &qs.TotalCount); err != nil {
			return nil, err
		}
		stats.Questions = append(stats.Questions, qs)
	}

	return stats, qRows.Err()
}

// CountAttempts returns how many times a student (by session token prefix/name) finished this quiz.
func (r *QuizRepository) CountAttempts(ctx context.Context, quizID uuid.UUID, studentName string) (int, error) {
	var count int
	err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM quiz_sessions
		WHERE quiz_id=$1 AND student_name=$2 AND finished_at IS NOT NULL`,
		quizID, studentName,
	).Scan(&count)
	return count, err
}
