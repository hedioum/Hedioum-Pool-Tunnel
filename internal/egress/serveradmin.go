package egress

import (
	"net"
	"sync"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/serveradmin"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// serverAdmin answers the owner's server ops (update, restart) on the admin stream; it
// is made on first use, once Version is set.
var (
	serverAdminOnce sync.Once
	serverAdmin     *serveradmin.Daemon
)

func serverOps() *serveradmin.Daemon {
	serverAdminOnce.Do(func() {
		if serverAdmin == nil {
			serverAdmin = serveradmin.NewDaemon(serveradmin.Default, Version)
		}
		if masterKey != "" && serverAdmin.ID == "" {
			serverAdmin.ID = serveradmin.ServerID(masterKey)
		}
	})
	return serverAdmin
}

// answerServerOp answers a server op on the admin stream. A change is handed to the
// helper only once the reply is written: the daemon may go down right after.
func answerServerOp(stream net.Conn, req users.AdminRequest) {
	reply, commit := serverOps().Do(req)
	err := tunproto.WriteJSON(stream, reply)
	if commit != nil {
		commit(err == nil)
	}
}
