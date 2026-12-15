package handler

import (
	"context"
	"fmt"
	"strings"

	"github.com/flynnkc/oci-frugal/src/pkg/ociapi"
	"github.com/oracle/oci-go-sdk/v65/containerinstances"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/database"
	"github.com/oracle/oci-go-sdk/v65/datascience"
	"github.com/oracle/oci-go-sdk/v65/goldengate"
	"github.com/oracle/oci-go-sdk/v65/integration"
	"github.com/oracle/oci-go-sdk/v65/mysql"
	"github.com/oracle/oci-go-sdk/v65/psql"
)

// powerAdapter is service-specific API wiring; orchestration remains in ResourceHandler.
type powerAdapter struct {
	read      func(context.Context, string) (string, error)
	write     func(context.Context, string, string) (string, error)
	setRegion func(string)
}

type powerStates struct{ on, off string }

var extendedStates = map[string]powerStates{
	"autonomousdatabase":         {"AVAILABLE", "STOPPED"},
	"instancepool":               {"RUNNING", "STOPPED"},
	"mysqldbsystem":              {"ACTIVE", "INACTIVE"},
	"mysqlheatwavecluster":       {"ACTIVE", "INACTIVE"},
	"datasciencenotebooksession": {"ACTIVE", "INACTIVE"},
	"datasciencemodeldeployment": {"ACTIVE", "INACTIVE"},
	"postgresqldbsystem":         {"ACTIVE", "INACTIVE"},
	"integrationinstance":        {"ACTIVE", "INACTIVE"},
	"containerinstance":          {"ACTIVE", "INACTIVE"},
	"goldengatedeployment":       {"ACTIVE", "INACTIVE"},
}

func (h *ResourceHandler) adapter(kind string) (powerAdapter, bool) {
	a, ok := h.extra[strings.ToLower(kind)]
	return a, ok
}
func (h *ResourceHandler) initServices(opts HandlerOpts, db *database.DatabaseClient) error {
	h.extra = make(map[string]powerAdapter)
	pools, err := core.NewComputeManagementClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize core client: %w", err)
	}
	pools.HTTPClient = sdkDispatcher(pools.HTTPClient, opts)
	my, err := mysql.NewDbSystemClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize mysql client: %w", err)
	}
	my.HTTPClient = sdkDispatcher(my.HTTPClient, opts)
	ds, err := datascience.NewDataScienceClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize datascience client: %w", err)
	}
	ds.HTTPClient = sdkDispatcher(ds.HTTPClient, opts)
	pg, err := psql.NewPostgresqlClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize psql client: %w", err)
	}
	pg.HTTPClient = sdkDispatcher(pg.HTTPClient, opts)
	integ, err := integration.NewIntegrationInstanceClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize integration client: %w", err)
	}
	integ.HTTPClient = sdkDispatcher(integ.HTTPClient, opts)
	ci, err := containerinstances.NewContainerInstanceClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize containerinstances client: %w", err)
	}
	ci.HTTPClient = sdkDispatcher(ci.HTTPClient, opts)
	gg, err := goldengate.NewGoldenGateClientWithConfigurationProvider(opts.ConfigProvider)
	if err != nil {
		return fmt.Errorf("initialize goldengate client: %w", err)
	}
	gg.HTTPClient = sdkDispatcher(gg.HTTPClient, opts)

	h.extra["autonomousdatabase"] = powerAdapter{
		setRegion: db.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (database.GetAutonomousDatabaseResponse, error) {
				return db.GetAutonomousDatabase(ctx, database.GetAutonomousDatabaseRequest{AutonomousDatabaseId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (database.StartAutonomousDatabaseResponse, error) {
					return db.StartAutonomousDatabase(ctx, database.StartAutonomousDatabaseRequest{AutonomousDatabaseId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (database.StopAutonomousDatabaseResponse, error) {
				return db.StopAutonomousDatabase(ctx, database.StopAutonomousDatabaseRequest{AutonomousDatabaseId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["instancepool"] = powerAdapter{
		setRegion: pools.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (core.GetInstancePoolResponse, error) {
				return pools.GetInstancePool(ctx, core.GetInstancePoolRequest{InstancePoolId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (core.StartInstancePoolResponse, error) {
					return pools.StartInstancePool(ctx, core.StartInstancePoolRequest{InstancePoolId: &id})
				})
				return value(r.OpcRequestId), err
			}
			if opts.Shutdown == "hard" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (core.StopInstancePoolResponse, error) {
					return pools.StopInstancePool(ctx, core.StopInstancePoolRequest{InstancePoolId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (core.SoftstopInstancePoolResponse, error) {
				return pools.SoftstopInstancePool(ctx, core.SoftstopInstancePoolRequest{InstancePoolId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["mysqldbsystem"] = powerAdapter{
		setRegion: my.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (mysql.GetDbSystemResponse, error) {
				return my.GetDbSystem(ctx, mysql.GetDbSystemRequest{DbSystemId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (mysql.StartDbSystemResponse, error) {
					return my.StartDbSystem(ctx, mysql.StartDbSystemRequest{DbSystemId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (mysql.StopDbSystemResponse, error) {
				return my.StopDbSystem(ctx, mysql.StopDbSystemRequest{DbSystemId: &id, StopDbSystemDetails: mysql.StopDbSystemDetails{ShutdownType: mysql.InnoDbShutdownModeFast}})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["mysqlheatwavecluster"] = powerAdapter{
		setRegion: my.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (mysql.GetHeatWaveClusterResponse, error) {
				return my.GetHeatWaveCluster(ctx, mysql.GetHeatWaveClusterRequest{DbSystemId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (mysql.StartHeatWaveClusterResponse, error) {
					return my.StartHeatWaveCluster(ctx, mysql.StartHeatWaveClusterRequest{DbSystemId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (mysql.StopHeatWaveClusterResponse, error) {
				return my.StopHeatWaveCluster(ctx, mysql.StopHeatWaveClusterRequest{DbSystemId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["datasciencenotebooksession"] = powerAdapter{
		setRegion: ds.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (datascience.GetNotebookSessionResponse, error) {
				return ds.GetNotebookSession(ctx, datascience.GetNotebookSessionRequest{NotebookSessionId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (datascience.ActivateNotebookSessionResponse, error) {
					return ds.ActivateNotebookSession(ctx, datascience.ActivateNotebookSessionRequest{NotebookSessionId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (datascience.DeactivateNotebookSessionResponse, error) {
				return ds.DeactivateNotebookSession(ctx, datascience.DeactivateNotebookSessionRequest{NotebookSessionId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["datasciencemodeldeployment"] = powerAdapter{
		setRegion: ds.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (datascience.GetModelDeploymentResponse, error) {
				return ds.GetModelDeployment(ctx, datascience.GetModelDeploymentRequest{ModelDeploymentId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (datascience.ActivateModelDeploymentResponse, error) {
					return ds.ActivateModelDeployment(ctx, datascience.ActivateModelDeploymentRequest{ModelDeploymentId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (datascience.DeactivateModelDeploymentResponse, error) {
				return ds.DeactivateModelDeployment(ctx, datascience.DeactivateModelDeploymentRequest{ModelDeploymentId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["postgresqldbsystem"] = powerAdapter{
		setRegion: pg.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (psql.GetDbSystemResponse, error) {
				return pg.GetDbSystem(ctx, psql.GetDbSystemRequest{DbSystemId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (psql.StartDbSystemResponse, error) {
					return pg.StartDbSystem(ctx, psql.StartDbSystemRequest{DbSystemId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (psql.StopDbSystemResponse, error) {
				return pg.StopDbSystem(ctx, psql.StopDbSystemRequest{DbSystemId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["integrationinstance"] = powerAdapter{
		setRegion: integ.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (integration.GetIntegrationInstanceResponse, error) {
				return integ.GetIntegrationInstance(ctx, integration.GetIntegrationInstanceRequest{IntegrationInstanceId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (integration.StartIntegrationInstanceResponse, error) {
					return integ.StartIntegrationInstance(ctx, integration.StartIntegrationInstanceRequest{IntegrationInstanceId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (integration.StopIntegrationInstanceResponse, error) {
				return integ.StopIntegrationInstance(ctx, integration.StopIntegrationInstanceRequest{IntegrationInstanceId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["containerinstance"] = powerAdapter{
		setRegion: ci.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (containerinstances.GetContainerInstanceResponse, error) {
				return ci.GetContainerInstance(ctx, containerinstances.GetContainerInstanceRequest{ContainerInstanceId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (containerinstances.StartContainerInstanceResponse, error) {
					return ci.StartContainerInstance(ctx, containerinstances.StartContainerInstanceRequest{ContainerInstanceId: &id})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (containerinstances.StopContainerInstanceResponse, error) {
				return ci.StopContainerInstance(ctx, containerinstances.StopContainerInstanceRequest{ContainerInstanceId: &id})
			})
			return value(r.OpcRequestId), err
		},
	}
	h.extra["goldengatedeployment"] = powerAdapter{
		setRegion: gg.SetRegion,
		read: func(ctx context.Context, id string) (string, error) {
			r, err := ociapi.Call(ctx, func(ctx context.Context) (goldengate.GetDeploymentResponse, error) {
				return gg.GetDeployment(ctx, goldengate.GetDeploymentRequest{DeploymentId: &id})
			})
			return string(r.LifecycleState), err
		},
		write: func(ctx context.Context, id, action string) (string, error) {
			if action == "on" {
				r, err := ociapi.Call(ctx, func(ctx context.Context) (goldengate.StartDeploymentResponse, error) {
					return gg.StartDeployment(ctx, goldengate.StartDeploymentRequest{DeploymentId: &id, StartDeploymentDetails: goldengate.DefaultStartDeploymentDetails{}})
				})
				return value(r.OpcRequestId), err
			}
			r, err := ociapi.Call(ctx, func(ctx context.Context) (goldengate.StopDeploymentResponse, error) {
				return gg.StopDeployment(ctx, goldengate.StopDeploymentRequest{DeploymentId: &id, StopDeploymentDetails: goldengate.DefaultStopDeploymentDetails{}})
			})
			return value(r.OpcRequestId), err
		},
	}

	return nil
}
