package cli

import "log/slog"

// startLogging builds the debug logger and makes it the default one. Nothing
// may reach stderr under the alt screen: slog.SetDefault also redirects the
// standard library's log package (net/http logs "Unsolicited response ..."
// through it) into the handler.
func startLogging(debug bool) (*slog.Logger, func(), error) {
	log, closeLog, err := debugLogger(debug)
	if err != nil {
		return nil, nil, err
	}
	slog.SetDefault(log)
	return log, closeLog, nil
}
