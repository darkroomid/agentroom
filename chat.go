package main

import "github.com/go-telegram/bot/models"

// Button is a button under a message. Data is what a tap hands back to the room:
// "run:<project>:<token>", "plan-ok:<project>:<id>", "approve:<project>:<order>" and so on.
type Button struct{ Label, Data string }

// inlineKeyboard is buttons as Telegram takes them.
func inlineKeyboard(kb [][]Button) *models.InlineKeyboardMarkup {
	rows := make([][]models.InlineKeyboardButton, len(kb))
	for i, row := range kb {
		for _, b := range row {
			rows[i] = append(rows[i], models.InlineKeyboardButton{Text: b.Label, CallbackData: b.Data})
		}
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: rows}
}
