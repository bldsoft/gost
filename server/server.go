package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/bldsoft/gost/log"
)

type Router = chi.Router

type connContextKey struct{}

var DefaultLogger func(next http.Handler) http.Handler = log.DefaultRequestLogger()

func defaultMiddlewares() chi.Middlewares {
	return chi.Middlewares{
		middleware.RequestID,
		middleware.Logger,
		middleware.Recoverer,
	}
}

type IMicroservice interface {
	BuildRoutes(Router)
	GetAsyncRunners() []AsyncRunner
}

type InitializableMicroservice interface {
	IMicroservice
	Initialize()
}

type Server struct {
	srv               *http.Server
	microservices     []IMicroservice
	commonMiddlewares chi.Middlewares
	runnerManager     *AsyncJobManager
	routerWrapper     func(http.Handler) http.Handler
	needHealthProbes  bool
	internalSrv       *InternalServer
	config            Config
}

func NewServer(config Config, microservices ...IMicroservice) *Server {

	srv := Server{
		srv: &http.Server{
			ConnContext: func(ctx context.Context, c net.Conn) context.Context {
				ctx = context.WithValue(ctx, connContextKey{}, c)

				return ctx
			},
			Handler:      nil,
			ReadTimeout:  time.Duration(config.ReadTimeoutMs) * time.Millisecond,
			WriteTimeout: time.Duration(config.WriteTimeoutMs) * time.Millisecond,
		},
		microservices:     microservices,
		commonMiddlewares: nil,
		runnerManager:     NewAsyncJobManager(),
		config:            config,
	}
	if config.EnableH2C {
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
		protocols.SetUnencryptedHTTP2(true)
		srv.srv.Protocols = protocols
	}
	middleware.DefaultLogger = DefaultLogger

	return &srv
}

func (s *Server) UseDefaultMiddlewares() *Server {
	s.commonMiddlewares = defaultMiddlewares()

	return s
}

func (s *Server) AppendMiddlewares(middlewares ...func(http.Handler) http.Handler) *Server {
	s.commonMiddlewares = append(s.commonMiddlewares, middlewares...)

	return s
}

func (s *Server) SetMiddlewares(middlewares ...func(http.Handler) http.Handler) *Server {
	s.commonMiddlewares = middlewares

	return s
}

func (s *Server) SetRouterWrapper(middleware func(http.Handler) http.Handler) *Server {
	s.routerWrapper = middleware

	return s
}

// WithHealthProbes with an InternalServer serves /probes/* only on that server and
// takes over its lifecycle; without one the probes stay on the main listener unless
// PROBES_BIND_ADDRESS is set.
func (s *Server) WithHealthProbes(v bool, internalSrv ...*InternalServer) *Server {
	s.needHealthProbes = v
	if len(internalSrv) > 1 {
		panic("server: WithHealthProbes accepts at most one internal server")
	}
	if len(internalSrv) == 1 {
		s.internalSrv = internalSrv[0]
	}

	return s
}

func (s *Server) AddAsyncRunners(runners ...AsyncRunner) *Server {
	s.runnerManager.Append(runners...)

	return s
}

func (s *Server) init() {
	http.Handle("/", s.handler())
}

// handler builds the routing without touching http.DefaultServeMux, so tests can call it.
func (s *Server) handler() http.Handler {
	s.resolveInternal()
	if !s.needHealthProbes {
		return s.appRouter()
	}

	var probes *probesController
	if s.internalSrv != nil {
		probes = newProbesController()
		s.internalSrv.router.Route("/probes", probes.Mount)
	}

	dynamicRouter := new(dynamicRouter)
	dynamicRouter.Set(s.probesOnlyRouter())
	go func() {
		dynamicRouter.Set(s.appRouter())
		if probes != nil {
			probes.SetReady(true)
		}
	}()

	return dynamicRouter
}

// resolveInternal drops an internal server without an address instead of letting it
// bind a random port, and creates one from PROBES_BIND_ADDRESS when probes are on.
func (s *Server) resolveInternal() {
	if s.internalSrv != nil && len(s.internalSrv.addr) == 0 {
		log.Warn("Internal server has no bind address and is disabled; probes stay on the main listener")
		s.internalSrv = nil
	}
	if s.internalSrv == nil && s.needHealthProbes && len(s.config.ProbesBindAddress) > 0 {
		s.internalSrv = NewInternalServer(s.config.ProbesBindAddress)
	}
}

func (s *Server) appRouter() http.Handler {
	defer func() {
		for _, microservice := range s.microservices {
			s.runnerManager.Append(microservice.GetAsyncRunners()...)
		}
		go s.runnerManager.Start()
	}()

	appRouter := s.newRouter(true)
	for _, m := range s.microservices {
		appRouter.Group(func(r chi.Router) {
			if im, ok := m.(InitializableMicroservice); ok {
				im.Initialize()
			}
			m.BuildRoutes(r)
		})
	}

	if s.routerWrapper != nil {
		return s.routerWrapper(appRouter)
	}

	return appRouter
}

func (s *Server) probesOnlyRouter() http.Handler {
	return s.newRouter(false)
}

func (s *Server) newRouter(isAppRouter bool) chi.Router {
	r := chi.NewMux()
	r.Use(s.commonMiddlewares...)
	r.Mount("/debug", profiler())
	if s.needHealthProbes && s.internalSrv == nil {
		r.Route("/probes", newProbesController().SetReady(isAppRouter).Mount)
	}

	return r
}

// TODO: drop once chi/v5 registers the goroutineleak profile itself.
func profiler() http.Handler {
	h := middleware.Profiler()
	if r, ok := h.(chi.Router); ok {
		r.Handle("/pprof/goroutineleak", pprof.Handler("goroutineleak"))
	}

	return h
}

func (s *Server) Start() {
	s.init()

	var (
		httpListener, httpsListener net.Listener
		err                         error
	)

	httpListener, err = net.Listen("tcp", s.config.ServiceBindAddress.HostPort())
	if err != nil {
		log.ErrorfWithFields(log.Fields{"err": err}, "Failed to create http listener on %s.", s.config.ServiceBindAddress.HostPort())
	}

	if s.config.TLS.IsTLSEnabled() {
		httpsListener, err = net.Listen("tcp", s.config.TLS.ServiceBindAddress.HostPort())
		if err != nil {
			log.ErrorfWithFields(log.Fields{"err": err}, "Failed to create https listener on %s", s.config.TLS.ServiceBindAddress.HostPort())
		}
	}

	s.serveListener(httpListener, "", "")
	s.serveListener(httpsListener, s.config.TLS.CertificatePath, s.config.TLS.KeyPath)
	s.serveInternal()

	s.gracefulShutdown()
}

func (s *Server) serveInternal() {
	if s.internalSrv == nil {
		return
	}

	if err := s.internalSrv.Listen(); err != nil {
		log.ErrorfWithFields(log.Fields{"err": err}, "Failed to create internal listener on %s.", s.internalSrv.addr.HostPort())

		return
	}

	go func() {
		if err := s.internalSrv.Run(); err != nil {
			log.Error(err.Error())
		}
	}()
}

func (s *Server) stopInternal(ctx context.Context) error {
	if s.internalSrv == nil {
		return nil
	}

	return s.internalSrv.Stop(ctx)
}

func (s *Server) serveListener(listener net.Listener, certPath, keyPath string) {
	if listener == nil {
		return
	}

	log.Infof("Server listening %s", listener.Addr().String())
	go func() {
		var err error
		if certPath != "" && keyPath != "" {
			err = s.srv.ServeTLS(listener, certPath, keyPath)
		} else {
			err = s.srv.Serve(listener)
		}
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error(err.Error())
		}
	}()
}

func (s *Server) gracefulShutdown() {
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
		syscall.SIGQUIT)
	defer stop()

	<-ctx.Done()

	timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errs := errors.Join(s.srv.Shutdown(ctx), s.stopInternal(timeout), s.runnerManager.Stop(timeout))

	if errs != nil {
		log.Errorf("Failed to shut down server gracefully\n%v", errs)
	} else {
		log.Info("Server gracefully stopped")
	}
}
