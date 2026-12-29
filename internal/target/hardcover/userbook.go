package hardcover

// userBookMethods is the shared shape of the user_books rows returned by
// the GetUserBook* lookup queries (they all spread the same fragment)
type userBookMethods interface {
	GetId() int
	GetStatusId() int
	GetBookId() int
	GetBook() userBookFieldsBookBooks
	GetEdition() userBookFieldsEditionEditions
	GetUserBookReads() []userBookFieldsUserBookReads
}

// UserBook is any of the generated user_books row types
type UserBook interface {
	userBookMethods
}

// AsUserBooks widens the generated user_books slices, whose getters have
// pointer receivers, so the four lookup queries can share one extraction path
func AsUserBooks[T any, P interface {
	userBookMethods
	*T
}](items []T) []UserBook {
	out := make([]UserBook, len(items))
	for i := range items {
		var p P = &items[i]
		out[i] = p
	}
	return out
}
